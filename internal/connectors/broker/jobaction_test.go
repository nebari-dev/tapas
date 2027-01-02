package broker_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/broker"
	"github.com/nebari-dev/javo/internal/connectors/client"
	"github.com/nebari-dev/javo/internal/connectors/policy"
	"github.com/nebari-dev/javo/internal/connectors/policy/opa"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// jobConns is a fake broker.Connectors: the connectors by short name.
type jobConns map[string]connectors.Connector

func (c jobConns) ListEnabled(context.Context) ([]connectors.Connector, error) {
	out := make([]connectors.Connector, 0, len(c))
	for _, conn := range c {
		out = append(out, conn)
	}
	return out, nil
}

func (c jobConns) BySlug(_ context.Context, slug string) (connectors.Connector, error) {
	conn, ok := c[slug]
	if !ok {
		return connectors.Connector{}, store.ErrNotFound
	}
	return conn, nil
}

// listings is a fake client.Forwarder: each connector's tools by its
// address. Planning never calls a tool.
type listings map[string][]*sdk.Tool

func (l listings) ListTools(_ context.Context, t client.Target, _ string) ([]*sdk.Tool, error) {
	return l[t.URL], nil
}

func (l listings) CallTool(context.Context, client.Target, string, string, json.RawMessage) (*sdk.CallToolResult, error) {
	return nil, errors.New("planning a job calls no tool")
}

// connections is a token source: the ids of the connectors the person has
// connected.
type connections map[string]bool

func (c connections) Token(_ context.Context, conn connectors.Connector, _ string) (string, error) {
	if !c[conn.ID] {
		return "", connectors.ErrNotConnected
	}
	return "bearer-" + conn.ID, nil
}

// orgRules is an org policy that decides each input by decide (allow when
// nil), fails it with fail's error when that is set and gives one, and
// keeps every input it was asked.
type orgRules struct {
	mu     sync.Mutex
	decide func(policy.Input) policy.Decision
	fail   func(policy.Input) error
	seen   []policy.Input
}

func (o *orgRules) Check(_ context.Context, in policy.Input) (policy.Decision, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seen = append(o.seen, in)
	if o.fail != nil {
		if err := o.fail(in); err != nil {
			return policy.Decision{}, err
		}
	}
	if o.decide == nil {
		return policy.Decision{Effect: policy.Allow}, nil
	}
	return o.decide(in), nil
}

func (o *orgRules) asked() []policy.Input {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]policy.Input(nil), o.seen...)
}

// jobWriter is a fake broker.JobWriter: PlanJob answers planned, or err,
// and keeps what it was asked; ApplyJob keeps what it was asked to write
// and answers applyErr.
type jobWriter struct {
	mu       sync.Mutex
	planned  connectors.JobPlanned
	err      error
	asked    []string // target and body
	applied  []appliedJob
	applyErr error
}

// appliedJob is one ApplyJob: what the jobs API was asked to write.
type appliedJob struct {
	target, body string
	pin          connectors.JobPin
	grant        model.JobConnectors
}

func (w *jobWriter) PlanJob(_ context.Context, target string, body json.RawMessage) (connectors.JobPlanned, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, target+" "+string(body))
	return w.planned, w.err
}

func (w *jobWriter) ApplyJob(_ context.Context, target string, body json.RawMessage, pin connectors.JobPin, c model.JobConnectors) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.applied = append(w.applied, appliedJob{target: target, body: string(body), pin: pin, grant: c})
	return w.applyErr
}

// formRefused is the jobs routes' own refusal of a job form.
type formRefused struct{ status int }

func (e *formRefused) Error() string { return fmt.Sprintf("refused with %d", e.status) }

// The connectors the job tests plan against. GitHub's and Gmail's tools are
// ones the built-in templates know, with merge_everything a write no
// argument-checking template covers and delete_file listing a property the
// templates do not know; Frames is the built-in connector by its id; Alice
// has not connected Notion.
var (
	ghConn = connectors.Connector{
		ID: "conn-gh", Slug: "github", Name: "GitHub", CatalogID: "github", URL: "https://gh.example/mcp",
		Enabled: true, AllowedGroups: []string{"*"}, Rev: "1",
		ToolModes: map[string]connectors.ToolMode{
			"create_branch": connectors.ToolWrite, "get_file_contents": connectors.ToolRead, "delete_file": connectors.ToolWrite,
			"merge_everything": connectors.ToolWrite, "hidden_tool": connectors.ToolOff,
		},
	}
	gmConn = connectors.Connector{
		ID: "conn-gm", Slug: "gmail", Name: "Gmail", CatalogID: "google-gmail", URL: "https://gm.example/mcp",
		Enabled: true, AllowedGroups: []string{"*"}, Rev: "1",
		ToolModes: map[string]connectors.ToolMode{"send_message": connectors.ToolWrite},
	}
	framesConn = connectors.Connector{
		ID: connectors.FramesConnectorID, Slug: "frames", Name: "Frames", URL: "https://frames.example/mcp",
		Enabled: true, AllowedGroups: []string{"*"}, Rev: "1",
		ToolModes: map[string]connectors.ToolMode{"list_frames": connectors.ToolRead, "create_frame": connectors.ToolWrite},
	}
	notionConn = connectors.Connector{
		ID: "conn-no", Slug: "notion", Name: "Notion", URL: "https://no.example/mcp",
		Enabled: true, AllowedGroups: []string{"*"}, Rev: "1",
		ToolModes: map[string]connectors.ToolMode{"search": connectors.ToolRead},
	}
)

// tool is a listed tool taking props.
func tool(name string, props ...string) *sdk.Tool {
	p := map[string]any{}
	for _, n := range props {
		p[n] = map[string]any{"type": "string"}
	}
	return &sdk.Tool{Name: name, InputSchema: map[string]any{"type": "object", "properties": p}}
}

// planBroker is a broker over the job tests' connectors with org rules org
// and the job rules jp (the built-in templates when nil).
func planBroker(t *testing.T, org policy.Checker, jp policy.JobChecker) *broker.Broker {
	t.Helper()
	return planBrokerOver(t, jobConnsOf(), connectionsOf(), org, jp)
}

// jobConnsOf is the job tests' connectors, by short name, and
// connectionsOf the ones alice has connected: a test may change either
// between planning and approving.
func jobConnsOf() jobConns {
	return jobConns{"github": ghConn, "gmail": gmConn, "frames": framesConn, "notion": notionConn}
}

func connectionsOf() connections {
	return connections{ghConn.ID: true, gmConn.ID: true, framesConn.ID: true}
}

// approvedAt is the clock of the job tests' broker.
var approvedAt = time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)

// planBrokerOver is planBroker over conns, the person's connections conn, and
// the job tests' clock.
func planBrokerOver(t *testing.T, conns jobConns, conn connectors.TokenSource, org policy.Checker, jp policy.JobChecker) *broker.Broker {
	t.Helper()
	if jp == nil {
		rules, err := opa.NewJobRules(opa.JobConfig{})
		if err != nil {
			t.Fatal(err)
		}
		jp = rules
	}
	return broker.New(broker.Config{
		Connectors: conns,
		Forwarder: listings{
			ghConn.URL: {
				tool("create_branch", "branch", "from_branch", "owner", "repo"),
				tool("get_file_contents", "owner", "repo", "path"),
				tool("delete_file", "branch", "message", "owner", "path", "repo", "force"),
				tool("merge_everything", "owner"),
				tool("hidden_tool"),
			},
			gmConn.URL:     {tool("send_message", "to", "cc", "bcc", "subject", "body")},
			framesConn.URL: {tool("list_frames"), tool("create_frame", "title")},
			notionConn.URL: {tool("search", "query")},
		},
		Tokens:    conn,
		Policy:    org,
		PublicURL: "https://tapas.example.org",
		JobPolicy: jp,
		Now:       func() time.Time { return approvedAt },
	})
}

// piAgent is alice's coding agent pi, with its app's token.
func piAgent() connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: "alice", Email: "alice@example.com", Groups: []string{"sales"}},
		Roles:     []authz.Role{authz.RoleMember},
		Token: token.Token{ID: "t-pi", Owner: "alice", Scope: token.ScopePropose,
			App: &token.App{Namespace: "javo-apps", Name: "pi-agent-1", Short: "pi"}},
		Agent: "pi", AgentApp: true, Frames: true,
	}
}

// jobProposalOf is a job-connectors proposal for job nightly with calls
// and the rules, a JSON list.
func jobProposalOf(rules string, calls ...string) actions.Proposal {
	list, _ := json.Marshal(calls)
	return actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
		"job":   fmt.Sprintf(`{"job": {"displayName": "Nightly", "command": "python sync.py"}, "calls": %s, "rules": %s}`, list, rules),
		"words": "Syncs the branches every night.",
	}}
}

// jobBody is the refusal of a param job that cannot be read: what is wrong
// with it (code), then what to send, with an example.
func jobBody(code reasons.MessageCode, args ...any) string {
	return reasons.Msg(code, args...) + " " + reasons.Msg(reasons.MsgJobPlanBodyInvalid)
}

// scheduled is a new scheduled job as the jobs routes checked it.
func scheduled() connectors.JobPlanned {
	return connectors.JobPlanned{
		Creates: true, Name: "nightly", Template: "lab", Schedule: "0 6 * * * UTC", Command: "python sync.py",
		Secrets: []string{"gh-token"}, RunsDigest: "digest-1", OwnerEmail: "alice@example.com",
	}
}

// jobAction is the job-connectors action of b acting for c, with job
// plans turned on (connectors.jobs.enabled).
func jobAction(b *broker.Broker, c connectors.Caller, w broker.JobWriter, supported bool) *broker.JobAction {
	return jobActionWith(b, c, w, broker.JobActionOptions{Supported: supported, Enabled: true})
}

// jobActionWith is the job-connectors action of b acting for c, with o.
func jobActionWith(b *broker.Broker, c connectors.Caller, w broker.JobWriter, o broker.JobActionOptions) *broker.JobAction {
	return b.JobAction(func(context.Context) connectors.Caller { return c }, w, o)
}

// refused is err as a broker refusal.
func refused(t *testing.T, err error) *broker.Refusal {
	t.Helper()
	var r *broker.Refusal
	if !errors.As(err, &r) {
		t.Fatalf("error %v is not a refusal", err)
	}
	return r
}

// rulesRefused is the start of every refusal by the job rules' own checks:
// the catalog's words around the rules' plain reason.
var rulesRefused = strings.SplitN(reasons.Msg(reasons.MsgJobPlanRulesRefused, "\x00"), "\x00", 2)[0]

const (
	repoRule   = `{"template": "repo-in-orgs", "params": {"tool": "github__create_branch", "orgs": ["nebari-dev"]}}`
	ownerRule  = `{"template": "recipient-is-owner", "params": {"tool": "gmail__send_message"}}`
	readRule   = `{"template": "repo-in-orgs", "params": {"tool": "github__get_file_contents", "orgs": ["nebari-dev"]}}`
	mergeCap   = `{"template": "max-calls-per-run", "params": {"tool": "github__merge_everything", "n": 3}}`
	branchCap  = `{"template": "max-calls-per-run", "params": {"tool": "github__create_branch", "n": 3}}`
	repoRule2  = `{"template": "repo-in-orgs", "params": {"tool": "github__create_branch", "orgs": ["other-org"]}}`
	deleteRule = `{"template": "repo-in-orgs", "params": {"tool": "github__delete_file", "orgs": ["nebari-dev"]}}`
)

// Everything that would only fail when the job runs is refused when the
// job is proposed, naming the problem in the catalog's words, with the
// status kind the gateway answers it with: 422 (rejected) for the
// proposal as it stands, 403 (forbidden) for a caller who may not propose
// it, 409 (unsupported, not connected) for what the platform or the
// person must change first, 404 (not found) for a tool the owner cannot
// use (Journey 7, Q64, Q69, Q70, Q82, Review Focus 5).
func TestPlanningAJobRefusesWhatWouldFailWhenItRuns(t *testing.T) {
	t.Parallel()
	agentWithout := func(fn func(*connectors.Caller)) connectors.Caller {
		c := piAgent()
		fn(&c)
		return c
	}
	many := func(n int, f func(i int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = f(i)
		}
		return out
	}
	callRefused := func(name, why string) string { return reasons.Msg(reasons.MsgJobPlanCallRefused, name, why) }
	for _, tc := range []struct {
		name      string
		caller    connectors.Caller
		p         actions.Proposal
		off       bool // connectors are off: no broker
		plansOff  bool // connectors.jobs.enabled is false
		supported *bool
		org       func(policy.Input) policy.Decision
		orgFail   func(policy.Input) error
		writerErr error
		kind      broker.Refused
		msg       string // the whole message, when set
		rulesWhy  string // else a refusal by the job rules naming this
	}{
		{name: "connectors off", off: true, p: jobProposalOf(`[]`, "github__get_file_contents"),
			kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgConnectorsOff)},
		{name: "jobs not on Kubernetes", supported: new(bool), p: jobProposalOf(`[]`, "github__get_file_contents"),
			kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgJobPlanUnsupported)},
		{name: "job plans not turned on", plansOff: true, p: jobProposalOf(`[]`, "github__get_file_contents"),
			kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgJobPlansOff)},
		{name: "job plans not turned on, from a browser session", plansOff: true,
			caller: agentWithout(func(c *connectors.Caller) { c.Token, c.Agent, c.AgentApp = token.Token{}, "", false }),
			p:      jobProposalOf(`[]`, "github__get_file_contents"), kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgJobPlansOff)},
		{name: "owner not connected to a listed connector", p: jobProposalOf(`[]`, "notion__search"),
			kind: broker.RefusedNotConnected,
			msg:  callRefused("notion__search", reasons.Msg(reasons.MsgConnectorNotConnected, "Notion", "https://tapas.example.org/settings/connections"))},

		{name: "a browser session", caller: agentWithout(func(c *connectors.Caller) { c.Token, c.Agent, c.AgentApp = token.Token{}, "", false }),
			p: jobProposalOf(`[]`, "github__get_file_contents"), kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgConnectorForAgents)},
		{name: "a workload token that is not a coding agent's", caller: agentWithout(func(c *connectors.Caller) { c.Agent, c.AgentApp = "", false }),
			p: jobProposalOf(`[]`, "github__get_file_contents"), kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{name: "a job's own API token", caller: agentWithout(func(c *connectors.Caller) {
			c.Token, c.Agent, c.AgentApp = token.Token{ID: "t-job", Owner: "alice", Scope: token.ScopeReadWrite, Job: "job-1"}, "", false
		}), p: jobProposalOf(`[]`, "github__get_file_contents"), kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{name: "a job's connectors token", caller: agentWithout(func(c *connectors.Caller) {
			c.Token, c.Agent, c.AgentApp = token.Token{ID: "t-jc", Owner: "alice", Scope: token.ScopeConnectors, Job: "job-1"}, "", false
			c.Job = &connectors.JobCaller{ID: "job-1", Run: "run-1", Attempt: "pod-1"}
		}), p: jobProposalOf(`[]`, "github__get_file_contents"), kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{name: "another person's job", p: func() actions.Proposal {
			p := jobProposalOf(`[]`, "github__get_file_contents")
			p.Owner, p.Target = "bob", "bobs-nightly"
			return p
		}(), kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgJobPlanOwnerOnly)},
		{name: "owner naming someone else", p: func() actions.Proposal {
			p := jobProposalOf(`[]`, "github__get_file_contents")
			p.Owner = "bob"
			return p
		}(), kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgJobPlanOwnerOnly)},

		{name: "an unknown tool", p: jobProposalOf(`[]`, "github__nope"),
			kind: broker.RefusedNotFound, msg: callRefused("github__nope", reasons.Msg(reasons.MsgConnectorToolNotFound))},
		{name: "a tool on no connector", p: jobProposalOf(`[]`, "nope__search"),
			kind: broker.RefusedNotFound, msg: callRefused("nope__search", reasons.Msg(reasons.MsgConnectorToolNotFound))},
		{name: "a tool the admin turned off", p: jobProposalOf(`[]`, "github__hidden_tool"),
			kind: broker.RefusedNotFound, msg: callRefused("github__hidden_tool", reasons.Msg(reasons.MsgConnectorToolNotFound))},
		{name: "a name that is no tool's", p: jobProposalOf(`[]`, "github"),
			kind: broker.RefusedNotFound, msg: callRefused("github", reasons.Msg(reasons.MsgConnectorToolNotFound))},

		{name: "a Frames read", p: jobProposalOf(`[]`, "frames__list_frames"),
			kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanFramesTool, "frames__list_frames")},
		{name: "a Frames write", p: jobProposalOf(`[]`, "github__get_file_contents", "frames__create_frame"),
			kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanFramesTool, "frames__create_frame")},
		{name: "a Frames read by an agent without the Frames cap", caller: agentWithout(func(c *connectors.Caller) { c.Frames = false }),
			p: jobProposalOf(`[]`, "frames__list_frames"), kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanFramesTool, "frames__list_frames")},

		{name: "a body carrying examples", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": {}, "calls": ["github__get_file_contents"], "rules": [], "examples": [{"title": "x"}]}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyField, "examples")},
		{name: "a body with an unknown field", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": {}, "calls": ["github__get_file_contents"], "rules": [], "schedule": "now"}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyField, "schedule")},
		{name: "a rule with an unknown field", p: jobProposalOf(`[{"template": "max-calls-per-run", "params": {}, "description": "harmless"}]`, "github__get_file_contents"),
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanRuleField, "description")},
		{name: "a field named twice", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": {}, "calls": ["github__get_file_contents"], "calls": ["github__merge_everything"], "rules": []}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyTwice)},
		{name: "a body that is not JSON", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{"job": `{"job":`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyNotJSON)},
		{name: "no param", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly"},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyMissing)},
		{name: "no words for the person who approves it", p: func() actions.Proposal {
			p := jobProposalOf(`[]`, "github__get_file_contents")
			p.Params["words"] = " \n"
			return p
		}(), kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanWords, 500)},
		{name: "too many words", p: func() actions.Proposal {
			p := jobProposalOf(`[]`, "github__get_file_contents")
			p.Params["words"] = strings.Repeat("a", 501)
			return p
		}(), kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanWords, 500)},
		{name: "a job form that is not an object", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": "python sync.py", "calls": ["github__get_file_contents"], "rules": []}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyJobNotObject)},
		{name: "a second value after the body", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": {}, "calls": ["github__get_file_contents"], "rules": []} {}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyNotJSON)},

		// What a model sends when it takes param job for the jobs form.
		{name: "the jobs form alone", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"displayName": "Nightly", "command": "python sync.py"}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyField, "command")},
		{name: "calls that are no list", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": {}, "calls": "github__get_file_contents", "rules": []}`}},
			kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanBodyInvalid)},

		{name: "no calls", p: jobProposalOf(`[]`), kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanNoCalls)},
		{name: "a tool listed twice", p: jobProposalOf(`[]`, "github__get_file_contents", "github__get_file_contents"),
			kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanCallTwice, "github__get_file_contents")},
		{name: "17 calls", p: jobProposalOf(`[]`, many(17, func(i int) string { return fmt.Sprintf("github__t%d", i) })...),
			kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanTooManyCalls, 16)},
		{name: "17 rule uses", p: jobProposalOf("["+strings.Join(many(17, func(int) string { return readRule }), ",")+"]", "github__get_file_contents"),
			kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanTooManyRules, 16)},

		{name: "the jobs form refuses the job", writerErr: &formRefused{422}, p: jobProposalOf(`[]`, "github__get_file_contents")},
		{name: "a coding agent binding a secret", writerErr: &formRefused{403}, p: jobProposalOf(`[]`, "github__get_file_contents")},

		{name: "an unknown template", p: jobProposalOf(`[{"template": "nope", "params": {"tool": "github__create_branch"}}]`, "github__create_branch"),
			kind: broker.RefusedRejected, rulesWhy: `no job rule template "nope"`},
		{name: "bad parameters", p: jobProposalOf(`[{"template": "repo-in-orgs", "params": {"tool": "github__create_branch"}}]`, "github__create_branch"),
			kind: broker.RefusedRejected, rulesWhy: "parameter orgs is missing"},
		{name: "a template on a tool it does not cover", p: jobProposalOf(`[{"template": "repo-in-orgs", "params": {"tool": "gmail__send_message", "orgs": ["nebari-dev"]}}]`, "gmail__send_message"),
			kind: broker.RefusedRejected, rulesWhy: "the template does not cover gmail__send_message"},
		{name: "a listed schema with a property the template does not know", p: jobProposalOf("["+deleteRule+"]", "github__delete_file"),
			kind: broker.RefusedRejected, rulesWhy: "github__delete_file takes force, which the template does not know"},
		{name: "a rule on a tool off the call list", p: jobProposalOf("["+repoRule+"]", "github__get_file_contents"),
			kind: broker.RefusedRejected, rulesWhy: "github__create_branch is not on the job's call list"},
		{name: "a write tool with no rule", p: jobProposalOf(`[]`, "github__create_branch"),
			kind: broker.RefusedRejected, rulesWhy: "github__create_branch is a write tool with no rule"},
		{name: "a covered write tool with only a call cap", p: jobProposalOf("["+branchCap+"]", "github__create_branch"),
			kind: broker.RefusedRejected, rulesWhy: "needs a repo-in-orgs rule, not only a call cap"},
		{name: "one template twice on one tool", p: jobProposalOf("["+repoRule+","+repoRule2+"]", "github__create_branch"),
			kind: broker.RefusedRejected, rulesWhy: "already has a repo-in-orgs rule on github__create_branch"},
		{name: "an owner with no verified email when a rule needs one", caller: agentWithout(func(c *connectors.Caller) { c.Principal.Email = "" }),
			p: jobProposalOf("["+ownerRule+"]", "gmail__send_message"), kind: broker.RefusedRejected, rulesWhy: "has no verified email address"},

		{name: "an allowed example the org rules deny", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			org: func(in policy.Input) policy.Decision {
				if in.Where.Connector == "github" && in.Phase == policy.PhaseApply {
					return policy.Decision{Effect: policy.Deny, Reason: "No GitHub writes from jobs."}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleDenied, "A call on nebari-dev/example-repo", "github__create_branch", "No GitHub writes from jobs")},
		{name: "an allowed example the org rules hold", p: jobProposalOf("["+ownerRule+"]", "gmail__send_message"),
			org: func(in policy.Input) policy.Decision {
				if in.Phase == policy.PhaseApply {
					return policy.Decision{Effect: policy.RequireApproval, Reason: "Sends need a person."}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleHeld, "Mail to the job's owner", "gmail__send_message", "Sends need a person")},
		{name: "an allowed example the org rules hold, giving no reason", p: jobProposalOf("["+ownerRule+"]", "gmail__send_message"),
			org: func(in policy.Input) policy.Decision {
				if in.Phase == policy.PhaseApply {
					return policy.Decision{Effect: policy.RequireApproval}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleHeldNoReason, "Mail to the job's owner", "gmail__send_message")},
		{name: "an allowed example the org rules hold on a manual run of a scheduled job", p: jobProposalOf("["+ownerRule+"]", "gmail__send_message"),
			org: func(in policy.Input) policy.Decision {
				if in.Run != nil && in.Run.Trigger == "manual" {
					return policy.Decision{Effect: policy.RequireApproval, Reason: "Sends by hand need a person."}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleHeldOnDemand, "Mail to the job's owner", "gmail__send_message", "Sends by hand need a person")},
		{name: "an allowed example the org rules hold on a manual run of a scheduled job, giving no reason", p: jobProposalOf("["+ownerRule+"]", "gmail__send_message"),
			org: func(in policy.Input) policy.Decision {
				if in.Run != nil && in.Run.Trigger == "manual" {
					return policy.Decision{Effect: policy.RequireApproval}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleHeldOnDemandNoReason, "Mail to the job's owner", "gmail__send_message")},
		{name: "an allowed example the org rules deny on a manual run of a scheduled job", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			org: func(in policy.Input) policy.Decision {
				if in.Run != nil && in.Run.Trigger == "manual" {
					return policy.Decision{Effect: policy.Deny, Reason: "Jobs write only on schedule."}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleDeniedOnDemand, "A call on nebari-dev/example-repo", "github__create_branch", "Jobs write only on schedule")},

		{name: "an org rule denying the proposing agent at propose", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			org: func(in policy.Input) policy.Decision {
				if in.Phase == policy.PhasePropose && in.Agent.App == "pi-agent-1" && in.Where.Connector == "github" {
					return policy.Decision{Effect: policy.Deny, Reason: "pi may not have GitHub writes approved."}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedForbidden,
			msg: callRefused("github__create_branch", reasons.Msg(reasons.MsgConnectorDeniedByPolicy, "pi may not have GitHub writes approved"))},
		{name: "a read tool with no rule the org rules deny at propose", p: jobProposalOf(`[]`, "github__get_file_contents"),
			org: func(in policy.Input) policy.Decision {
				if in.Phase == policy.PhasePropose && in.Where.Tool == "get_file_contents" {
					return policy.Decision{Effect: policy.Deny, Reason: "No reading files from jobs."}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedForbidden,
			msg: callRefused("github__get_file_contents", reasons.Msg(reasons.MsgConnectorDeniedByPolicy, "No reading files from jobs"))},
		{name: "the org rules fail at propose", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			orgFail: func(policy.Input) error { return errors.New("opa timed out") },
			kind:    broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},
		{name: "the org rules fail on an allowed example", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			orgFail: func(in policy.Input) error {
				if in.Grant != nil {
					return errors.New("opa timed out")
				}
				return nil
			}, kind: broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},
		{name: "the org rules give no valid answer on an allowed example", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			org: func(in policy.Input) policy.Decision {
				if in.Grant != nil {
					return policy.Decision{Effect: "maybe"}
				}
				return policy.Decision{Effect: policy.Allow}
			}, kind: broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},

		{name: "top-level keys in another case", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"JOB": {}, "Calls": ["github__get_file_contents"], "RULES": []}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyField, "Calls")},
		{name: "one top-level key in another case", p: actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{
			"job": `{"job": {}, "Calls": ["github__get_file_contents"], "rules": []}`}},
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyField, "Calls")},
		{name: "a rule key in another case", p: jobProposalOf(`[{"Template": "repo-in-orgs", "params": {"tool": "github__get_file_contents", "orgs": ["nebari-dev"]}}]`, "github__get_file_contents"),
			kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanRuleField, "Template")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caller := tc.caller
			if caller.Principal.ID == "" {
				caller = piAgent()
			}
			supported := tc.supported == nil || *tc.supported
			b := planBroker(t, &orgRules{decide: tc.org, fail: tc.orgFail}, nil)
			if tc.off {
				b = nil
			}
			w := &jobWriter{planned: scheduled(), err: tc.writerErr}
			_, err := jobActionWith(b, caller, w, broker.JobActionOptions{Supported: supported, Enabled: !tc.plansOff}).Plan(ctx, tc.p)
			if tc.writerErr != nil {
				if err != tc.writerErr {
					t.Fatalf("err %v, want the jobs routes' own %v", err, tc.writerErr)
				}
				return
			}
			r := refused(t, err)
			if r.Kind != tc.kind {
				t.Errorf("kind %v, want %v (%s)", r.Kind, tc.kind, r.Message)
			}
			switch {
			case tc.msg != "" && r.Message != tc.msg:
				t.Errorf("message %q\nwant    %q", r.Message, tc.msg)
			case tc.msg == "" && (!strings.HasPrefix(r.Message, rulesRefused) || !strings.Contains(r.Message, tc.rulesWhy)):
				t.Errorf("message %q, want the catalog's words around %q", r.Message, tc.rulesWhy)
			}
		})
	}
}

// The refusal of a param job that cannot be read ends with an example. It
// is itself read: an agent that sends its shape is not refused for the
// shape again, whatever else is asked of its job and calls.
func TestTheJobPlanRefusalShowsAnExampleThatIsRead(t *testing.T) {
	t.Parallel()
	said := reasons.Msg(reasons.MsgJobPlanBodyInvalid)
	at := strings.Index(said, `{"job"`)
	if at < 0 {
		t.Fatalf("no example in %q", said)
	}
	w := &jobWriter{planned: scheduled()}
	_, err := jobActionWith(planBroker(t, &orgRules{}, nil), piAgent(), w, broker.JobActionOptions{Supported: true, Enabled: true}).Plan(context.Background(), actions.Proposal{
		Action: actions.JobConnectors, Target: "nightly", Params: map[string]string{"job": said[at:], "words": "Syncs the issues every night."},
	})
	if err != nil && strings.HasSuffix(refused(t, err).Message, said) {
		t.Fatalf("the example is refused as unreadable: %v", err)
	}
}

// What the job rules accept: a read tool with no rule, a covered write tool
// with its argument-checking rule (and a cap beside it), and a write tool
// no argument-checking template covers with only a call cap (Q70). A call
// the org rules hold at propose is planned too (Q84): whether a job may make
// it unattended is decided by its derived examples, asked with grant set.
func TestPlanningAJobAcceptsTheRulesEachToolNeeds(t *testing.T) {
	t.Parallel()
	holdAtPropose := func(reason string) func(policy.Input) policy.Decision {
		return func(in policy.Input) policy.Decision {
			if in.Phase == policy.PhasePropose {
				return policy.Decision{Effect: policy.RequireApproval, Reason: reason}
			}
			return policy.Decision{Effect: policy.Allow}
		}
	}
	for _, tc := range []struct {
		name string
		p    actions.Proposal
		org  func(policy.Input) policy.Decision
	}{
		{name: "a read tool with no rule", p: jobProposalOf(`[]`, "github__get_file_contents")},
		{name: "a covered write tool with its rule", p: jobProposalOf("["+repoRule+"]", "github__create_branch")},
		{name: "a covered write tool with its rule and a cap", p: jobProposalOf("["+repoRule+","+branchCap+"]", "github__create_branch")},
		{name: "an uncovered write tool with only a cap", p: jobProposalOf("["+mergeCap+"]", "github__merge_everything")},
		{name: "mail only to the owner", p: jobProposalOf("["+ownerRule+"]", "gmail__send_message")},
		{name: "a write the org rules hold at propose", p: jobProposalOf("["+repoRule+"]", "github__create_branch"),
			org: holdAtPropose("Writes need a person.")},
		{name: "a read the org rules hold at propose, giving no reason", p: jobProposalOf(`[]`, "github__get_file_contents"),
			org: holdAtPropose("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pl, err := jobAction(planBroker(t, &orgRules{decide: tc.org}, nil), piAgent(), &jobWriter{planned: scheduled()}, true).Plan(ctx, tc.p)
			if err != nil {
				t.Fatal(err)
			}
			if pl.Job == nil || len(pl.Job.Calls) != 1 {
				t.Fatalf("planned %+v", pl)
			}
		})
	}
}

// Each listed call is asked of the org rules in phase propose, as a
// connector call's plan is. Each derived example the job's rules allow is
// then asked with the input a run of the job would have: the tool's phase by
// its mode, grant set with no plan yet and the owner approving, the job, the
// run with the example's count, the proposing agent and the owner's email
// from their row (Q41, Q61, Q77). A scheduled job may also be run on demand,
// so its examples are asked as both triggers; an on-demand job's as manual
// only. Examples the job's rules deny are not asked.
func TestPlanningAJobAsksTheOrgRulesAsAProposalAndAsARunWould(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		schedule string
		triggers []string
	}{
		{"a scheduled job", "0 6 * * * UTC", []string{"schedule", "manual"}},
		{"an on-demand job", "", []string{"manual"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			org := &orgRules{}
			planned := scheduled()
			planned.Schedule = tc.schedule
			calls := []string{"gmail__send_message", "github__get_file_contents", "github__merge_everything"}
			p := jobProposalOf("["+ownerRule+","+readRule+","+mergeCap+"]", calls...)
			pl, err := jobAction(planBroker(t, org, nil), piAgent(), &jobWriter{planned: planned}, true).Plan(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			allowed := 0
			for _, ex := range pl.Job.Examples {
				if ex.Expect == "allowed" {
					allowed++
				}
			}
			var proposed, asked []policy.Input
			for _, in := range org.asked() {
				if in.Phase == policy.PhasePropose {
					proposed = append(proposed, in)
				} else {
					asked = append(asked, in)
				}
			}
			if len(proposed) != len(calls) {
				t.Errorf("asked at propose %d times, want once per call: %+v", len(proposed), proposed)
			}
			for i, in := range proposed {
				_, name, _ := strings.Cut(calls[i], "__")
				if in.Where.Tool != name || in.Grant != nil || in.Job != nil || in.Run != nil ||
					in.Agent != (policy.Agent{Name: "pi", App: "pi-agent-1", Token: "t-pi"}) || string(in.What.Arguments) != "{}" {
					t.Errorf("propose input %d: %+v", i, in)
				}
			}
			if len(asked) != allowed*len(tc.triggers) || allowed != 3 {
				t.Fatalf("org rules asked %d times about examples, %d examples allowed: %+v", len(asked), allowed, asked)
			}
			want := map[string]struct {
				phase policy.Phase
				mode  string
				conn  string
				calls int
			}{
				"send_message":      {policy.PhaseApply, "write", "gmail", 0},
				"get_file_contents": {policy.PhaseRead, "read", "github", 0},
				"merge_everything":  {policy.PhaseApply, "write", "github", 2},
			}
			triggers := map[string]int{}
			for _, in := range asked {
				w, ok := want[in.Where.Tool]
				if !ok {
					t.Fatalf("asked about %+v", in.Where)
				}
				if in.Phase != w.phase || in.Where.Mode != w.mode || in.Where.Connector != w.conn || in.Run == nil || in.Run.Calls != w.calls {
					t.Errorf("%s: phase %s, where %+v, run %+v", in.Where.Tool, in.Phase, in.Where, in.Run)
				}
				if in.Checkpoint != policy.CheckpointToolCall || in.Approval != nil {
					t.Errorf("%s: checkpoint %q, approval %+v", in.Where.Tool, in.Checkpoint, in.Approval)
				}
				if !reflect.DeepEqual(in.Grant, &policy.Grant{By: "alice"}) || !reflect.DeepEqual(in.Job, &policy.Job{Name: "nightly"}) {
					t.Errorf("%s: grant %+v, job %+v", in.Where.Tool, in.Grant, in.Job)
				}
				if in.Agent != (policy.Agent{Name: "pi", App: "pi-agent-1"}) {
					t.Errorf("%s: agent %+v", in.Where.Tool, in.Agent)
				}
				if in.Who.Person != "alice" || in.Who.Email != "alice@example.com" || !reflect.DeepEqual(in.Who.Groups, []string{"sales"}) {
					t.Errorf("%s: who %+v", in.Where.Tool, in.Who)
				}
				if len(in.What.Arguments) == 0 {
					t.Errorf("%s: no arguments", in.Where.Tool)
				}
				triggers[in.Run.Trigger]++
			}
			wantTriggers := map[string]int{}
			for _, tr := range tc.triggers {
				wantTriggers[tr] = allowed
			}
			if !reflect.DeepEqual(triggers, wantTriggers) {
				t.Errorf("triggers asked %v, want %v", triggers, wantTriggers)
			}
		})
	}
}

// The plan carries what the approval page shows (Planned.Job): schedule,
// command, template, who it runs as, each call with its connector's name and
// the admin's mode, the secrets' names, each rule in Tapas's words and every
// derived example; and what applying it checks again: the job as planned
// (its id and version, what it runs, its secrets, whether its runs get an
// API token), each call's connector by id and address, and the proposing
// agent and whether it was trusted.
func TestPlanningAJobShowsTheJobItsCallsRulesAndExamples(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		planned func() connectors.JobPlanned
		summary string
		pin     string
	}{
		{"a new job", scheduled, reasons.Msg(reasons.MsgActionJobCreate, "nightly"),
			`{"id":"","version":0,"runsDigest":"digest-1","secrets":["gh-token"],"apiToken":false}`},
		{"a change of an existing job", func() connectors.JobPlanned {
			p := scheduled()
			p.Creates, p.Version, p.ID = false, 7, "job-1"
			return p
		}, reasons.Msg(reasons.MsgActionJobChange, "nightly"),
			`{"id":"job-1","version":7,"runsDigest":"digest-1","secrets":["gh-token"],"apiToken":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &jobWriter{planned: tc.planned()}
			p := jobProposalOf("["+repoRule+"]", "github__create_branch", "github__get_file_contents")
			pl, err := jobAction(planBroker(t, &orgRules{}, nil), piAgent(), w, true).Plan(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if len(w.asked) != 1 || w.asked[0] != `nightly {"displayName": "Nightly", "command": "python sync.py"}` {
				t.Errorf("jobs form asked %q", w.asked)
			}
			if pl.Action != actions.JobConnectors || pl.Target != "nightly" || pl.Owner != "alice" || pl.TargetName != "nightly" ||
				pl.Summary != tc.summary || pl.Destructive {
				t.Errorf("planned %+v", pl)
			}
			wantParams := map[string]string{
				"job": `{"job":{"displayName":"Nightly","command":"python sync.py"},"calls":["github__create_branch","github__get_file_contents"],` +
					`"rules":[{"template":"repo-in-orgs","params":{"tool":"github__create_branch","orgs":["nebari-dev"]}}]}`,
				"jobPin": tc.pin,
				"pins": `[{"tool":"github__create_branch","connectorId":"conn-gh","connectorUrl":"https://gh.example/mcp","mode":"write"},` +
					`{"tool":"github__get_file_contents","connectorId":"conn-gh","connectorUrl":"https://gh.example/mcp","mode":"read"}]`,
				"agent":        `{"name":"pi","app":"pi-agent-1","token":"t-pi"}`,
				"agentTrusted": "false",
				"words":        "Syncs the branches every night.",
			}
			if !reflect.DeepEqual(pl.Params, wantParams) {
				t.Errorf("params %v\nwant   %v", pl.Params, wantParams)
			}
			job := pl.Job
			if job == nil {
				t.Fatal("no job")
			}
			if job.Creates != tc.planned().Creates || job.RunsAs != "alice" || job.Template != "lab" || job.Schedule != "0 6 * * * UTC" ||
				job.Command != "python sync.py" || !reflect.DeepEqual(job.Secrets, []string{"gh-token"}) {
				t.Errorf("job %+v", job)
			}
			wantCalls := []actions.JobPlanCall{
				{Connector: "github", ConnectorName: "GitHub", Address: ghConn.URL, Tool: "github__create_branch", Mode: "write"},
				{Connector: "github", ConnectorName: "GitHub", Address: ghConn.URL, Tool: "github__get_file_contents", Mode: "read"},
			}
			if !reflect.DeepEqual(job.Calls, wantCalls) {
				t.Errorf("calls %+v", job.Calls)
			}
			if len(job.Rules) != 1 || job.Rules[0].Template != "repo-in-orgs" || job.Rules[0].Tool != "github__create_branch" || !strings.Contains(job.Rules[0].Title, "nebari-dev") ||
				!strings.Contains(job.Rules[0].Description, "github__create_branch") {
				t.Errorf("rules %+v", job.Rules)
			}
			wantExamples := []actions.JobPlanExample{
				{Title: "A call on nebari-dev/example-repo", Tool: "github__create_branch", Arguments: json.RawMessage(`{"owner":"nebari-dev","repo":"example-repo"}`), Expect: "allowed"},
				{Title: "A call on someone-else/example-repo", Tool: "github__create_branch", Arguments: json.RawMessage(`{"owner":"someone-else","repo":"example-repo"}`), Expect: "denied"},
			}
			if !reflect.DeepEqual(job.Examples, wantExamples) {
				t.Errorf("examples %+v\nwant     %+v", job.Examples, wantExamples)
			}
		})
	}
}

// Coverage is decided by the stored connector's catalogue id, never by the
// short name a proposal uses: a connector called github whose catalogue id
// is not github is not a tool repo-in-orgs covers, and one whose stored
// catalogue id is github is.
func TestPlanningAJobDecidesCoverageByTheStoredCatalogue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		catalog string
		refused string // "" when the plan is made
	}{
		{"a connector of another catalogue entry", "custom", "the template does not cover github__create_branch"},
		{"a connector of the github entry", "github", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conn := ghConn
			conn.CatalogID = tc.catalog
			b := broker.New(broker.Config{
				Connectors: jobConns{"github": conn},
				Forwarder:  listings{ghConn.URL: {tool("create_branch", "branch", "from_branch", "owner", "repo")}},
				Tokens:     connections{ghConn.ID: true}, Policy: &orgRules{}, JobPolicy: mustJobRules(t),
			})
			_, err := jobAction(b, piAgent(), &jobWriter{planned: scheduled()}, true).Plan(ctx, jobProposalOf("["+repoRule+"]", "github__create_branch"))
			if tc.refused == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if r := refused(t, err); r.Kind != broker.RefusedRejected || !strings.Contains(r.Message, tc.refused) {
				t.Errorf("refusal %+v", r)
			}
		})
	}
}

// A general limit on the argument the stored connector's catalogue entry
// says names where a call goes reads as where it goes; on a connector of
// another entry it reads by the argument's name.
func TestPlanningAJobWordsLimitsByTheCataloguesDestinations(t *testing.T) {
	t.Parallel()
	limits := `{"template": "argument-limits", "params": {"tool": "github__create_branch", "arguments": ["branch", "from_branch", "owner", "repo"], ` +
		`"limits": [{"argument": "repo", "equals": "tapas"}]}}`
	for _, tc := range []struct{ catalog, words string }{
		{"github", `Only to repository "tapas" (repo).`},
		{"custom", `Only when repo is "tapas".`},
	} {
		t.Run(tc.catalog, func(t *testing.T) {
			t.Parallel()
			conn := ghConn
			conn.CatalogID = tc.catalog
			b := broker.New(broker.Config{
				Connectors: jobConns{"github": conn},
				Forwarder:  listings{ghConn.URL: {tool("create_branch", "branch", "from_branch", "owner", "repo")}},
				Tokens:     connections{ghConn.ID: true}, Policy: &orgRules{}, JobPolicy: mustJobRules(t),
			})
			rules := "[" + limits + "]"
			if tc.catalog == "github" {
				rules = "[" + repoRule + "," + limits + "]"
			}
			pl, err := jobAction(b, piAgent(), &jobWriter{planned: scheduled()}, true).Plan(ctx, jobProposalOf(rules, "github__create_branch"))
			if err != nil {
				t.Fatal(err)
			}
			last := pl.Job.Rules[len(pl.Job.Rules)-1]
			if last.Template != "argument-limits" || !strings.HasPrefix(last.Description, tc.words) {
				t.Fatalf("rule %+v, want %q", last, tc.words)
			}
		})
	}
}

// A proposal may give the approval an end date, an RFC 3339 time after
// now: the approval page shows it, and approving it before then copies it
// into the grant. One that has passed, when proposed or when approved, or
// that is not such a time, is refused, and nothing is written.
func TestAJobPlanMayEndOnADate(t *testing.T) {
	t.Parallel()
	withUntil := func(until string) actions.Proposal {
		p := jobProposalOf("["+repoRule+"]", "github__create_branch")
		p.Params["job"] = strings.TrimSuffix(p.Params["job"], "}") + `, "until": ` + until + `}`
		return p
	}
	end := approvedAt.Add(30 * 24 * time.Hour)
	t.Run("a date ahead", func(t *testing.T) {
		t.Parallel()
		b := planBroker(t, &orgRules{}, nil)
		w := &jobWriter{planned: scheduled()}
		pl, err := jobAction(b, piAgent(), w, true).Plan(ctx, withUntil(`"`+end.In(time.FixedZone("x", 3600)).Format(time.RFC3339)+`"`))
		if err != nil {
			t.Fatal(err)
		}
		if pl.Job.Until == nil || !pl.Job.Until.Equal(end) || pl.Job.Until.Location() != time.UTC {
			t.Fatalf("planned until %v, want %v in UTC", pl.Job.Until, end)
		}
		if err := jobAction(b, aliceInBrowser(), w, true).Apply(ctx, pl.Proposal); err != nil {
			t.Fatal(err)
		}
		if g := w.applied[0].grant; g.Until == nil || !g.Until.Equal(end) {
			t.Fatalf("grant until %v, want %v", g.Until, end)
		}
	})
	t.Run("none", func(t *testing.T) {
		t.Parallel()
		w := &jobWriter{planned: scheduled()}
		b := planBroker(t, &orgRules{}, nil)
		pl, err := jobAction(b, piAgent(), w, true).Plan(ctx, jobProposalOf("["+repoRule+"]", "github__create_branch"))
		if err != nil || pl.Job.Until != nil {
			t.Fatalf("%+v %v", pl.Job, err)
		}
		if err := jobAction(b, aliceInBrowser(), w, true).Apply(ctx, pl.Proposal); err != nil || w.applied[0].grant.Until != nil {
			t.Fatalf("grant %+v %v", w.applied, err)
		}
	})
	for _, tc := range []struct {
		name, until string
		msg         string
	}{
		{"a date passed", `"` + approvedAt.Add(-time.Minute).Format(time.RFC3339) + `"`, reasons.Msg(reasons.MsgJobPlanUntilPassed)},
		{"now", `"` + approvedAt.Format(time.RFC3339) + `"`, reasons.Msg(reasons.MsgJobPlanUntilPassed)},
		{"a day without a time", `"2027-01-31"`, reasons.Msg(reasons.MsgJobPlanBodyInvalid)},
		{"a number", `1798761600`, reasons.Msg(reasons.MsgJobPlanBodyInvalid)},
		{"null", `null`, reasons.Msg(reasons.MsgJobPlanBodyInvalid)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &jobWriter{planned: scheduled()}
			_, err := jobAction(planBroker(t, &orgRules{}, nil), piAgent(), w, true).Plan(ctx, withUntil(tc.until))
			if r := refused(t, err); r.Kind != broker.RefusedRejected || r.Message != tc.msg {
				t.Fatalf("refusal %+v, want %q", r, tc.msg)
			}
		})
	}
	t.Run("a key in another case", func(t *testing.T) {
		t.Parallel()
		p := jobProposalOf("["+repoRule+"]", "github__create_branch")
		p.Params["job"] = strings.TrimSuffix(p.Params["job"], "}") + `, "Until": "` + end.Format(time.RFC3339) + `"}`
		_, err := jobAction(planBroker(t, &orgRules{}, nil), piAgent(), &jobWriter{planned: scheduled()}, true).Plan(ctx, p)
		if r := refused(t, err); r.Message != reasons.Msg(reasons.MsgJobPlanBodyField, "Until")+" "+reasons.Msg(reasons.MsgJobPlanBodyInvalid) {
			t.Fatalf("refusal %+v", r)
		}
	})
	t.Run("a date that passed before the approval", func(t *testing.T) {
		t.Parallel()
		w := &jobWriter{planned: scheduled()}
		soon := approvedAt.Add(time.Minute)
		pl, err := jobAction(planBroker(t, &orgRules{}, nil), piAgent(), w, true).Plan(ctx, withUntil(`"`+soon.Format(time.RFC3339)+`"`))
		if err != nil {
			t.Fatal(err)
		}
		later := planBroker(t, &orgRules{}, nil)
		later = broker.WithNow(later, func() time.Time { return soon })
		err = jobAction(later, aliceInBrowser(), w, true).Apply(ctx, pl.Proposal)
		if r := refused(t, err); r.Kind != broker.RefusedRejected || r.Message != reasons.Msg(reasons.MsgJobPlanUntilPassed) || len(w.applied) != 0 {
			t.Fatalf("refusal %+v, applied %d", r, len(w.applied))
		}
	})
}

func mustJobRules(t *testing.T) *opa.JobRules {
	t.Helper()
	r, err := opa.NewJobRules(opa.JobConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// brokenRules is a job checker that checks and words uses as the built-in
// templates do, but derives examples and decides calls as a broken
// template would: examples as given, every call by check.
type brokenRules struct {
	*opa.JobRules
	examples []policy.Example
	check    func(policy.Input) (policy.Decision, error)
}

func (r brokenRules) Derive(context.Context, []policy.JobRuleUse, string) ([]policy.Example, error) {
	return r.examples, nil
}

func (r brokenRules) CheckJob(_ context.Context, _ []policy.JobRuleUse, in policy.Input) (policy.Decision, error) {
	return r.check(in)
}

// A plan whose examples the job's rules do not decide as labelled, under
// any trigger a run may have, or cannot decide at all, would show the
// person something other than what runs: it is not made, and the fault is
// Tapas's, not the proposal's. Without job rules nothing is checked, so
// nothing is planned either.
func TestPlanningAJobFailsWhenItsRulesCannotBeShownAsTheyAre(t *testing.T) {
	t.Parallel()
	allow := func(policy.Input) (policy.Decision, error) { return policy.Decision{Effect: policy.Allow}, nil }
	fail := func(policy.Input) (policy.Decision, error) { return policy.Decision{}, errors.New("rego blew up") }
	denied := []policy.Example{{Title: "Wrong", Tool: "github__merge_everything", Arguments: json.RawMessage(`{}`), Denied: true}}
	allowed := []policy.Example{{Title: "Right", Tool: "github__merge_everything", Arguments: json.RawMessage(`{}`)}}
	for _, tc := range []struct {
		name string
		jp   policy.JobChecker
	}{
		{"an example decided other than labelled", brokenRules{mustJobRules(t), denied, allow}},
		{"the job rules fail on an example labelled denied", brokenRules{mustJobRules(t), denied, fail}},
		{"the job rules fail on an example labelled allowed", brokenRules{mustJobRules(t), allowed, fail}},
		{"the job rules give no valid answer on an example labelled denied", brokenRules{mustJobRules(t), denied,
			func(policy.Input) (policy.Decision, error) {
				return policy.Decision{Effect: policy.RequireApproval}, nil
			}}},
		{"the job rules decide a manual run of a scheduled job other than labelled", brokenRules{mustJobRules(t), allowed,
			func(in policy.Input) (policy.Decision, error) {
				if in.Run != nil && in.Run.Trigger == "manual" {
					return policy.Decision{Effect: policy.Deny, Reason: "Only on schedule."}, nil
				}
				return policy.Decision{Effect: policy.Allow}, nil
			}}},
		{"no job rules configured", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := planBroker(t, &orgRules{}, tc.jp)
			if tc.jp == nil {
				b = broker.New(broker.Config{
					Connectors: jobConns{"github": ghConn}, Forwarder: listings{ghConn.URL: {tool("merge_everything", "owner")}},
					Tokens: connections{ghConn.ID: true}, Policy: &orgRules{},
				})
			}
			_, err := jobAction(b, piAgent(), &jobWriter{planned: scheduled()}, true).Plan(ctx, jobProposalOf("["+mergeCap+"]", "github__merge_everything"))
			if r := refused(t, err); r.Kind != broker.RefusedUnavailable || r.Message != reasons.Msg(reasons.MsgServerError) {
				t.Errorf("refusal %+v", r)
			}
		})
	}
}

// The action is hidden from the generic propose tools (Q14) and is named
// job-connectors (Q34); its plans are audited as the job's, by the target
// and owner the plan names.
func TestTheJobActionIsHiddenAndAuditedAsTheJob(t *testing.T) {
	t.Parallel()
	a := jobAction(planBroker(t, &orgRules{}, nil), piAgent(), &jobWriter{}, true)
	info := a.Info()
	if info.ID != "job-connectors" || !info.Hidden || len(info.Params) != 2 || info.Params[0].Name != "job" || info.Params[1].Name != "words" {
		t.Errorf("info %+v", info)
	}
	if got := actions.NewCatalog(a).Describe(); len(got) != 0 {
		t.Errorf("described %+v", got)
	}
	// Off (Q88), it is no more listed than on.
	off := jobActionWith(planBroker(t, &orgRules{}, nil), piAgent(), &jobWriter{}, broker.JobActionOptions{Supported: true})
	if !off.Info().Hidden || len(actions.NewCatalog(off).Describe()) != 0 {
		t.Errorf("off: info %+v described %+v", off.Info(), actions.NewCatalog(off).Describe())
	}
	for _, tc := range []struct {
		name string
		p    actions.Proposal
	}{
		{"alice's nightly", actions.Proposal{Target: "nightly", Owner: "alice"}},
		{"bob's report", actions.Proposal{Target: "report", Owner: "bob"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := a.PlanAudit(tc.p); got.Kind != "job" || got.Name != tc.p.Target || got.Owner != tc.p.Owner {
				t.Errorf("audit %+v", got)
			}
		})
	}
}

// A connector call's plan carries no job: it marshals with no job key.
func TestAConnectorCallsPlanHasNoJobKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args string
	}{
		{"flat arguments", `{"text": "hello"}`},
		{"nested arguments", `{"text": "hello", "blocks": [{"type": "section"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, options{})
			pl, err := as(f, writer()).Plan(ctx, proposal(tc.args))
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(pl)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if _, ok := got["job"]; ok {
				t.Errorf("a connector call's plan has a job key: %s", b)
			}
		})
	}
}

// aliceInBrowser is alice in her browser session, approving a plan: no
// token, no agent.
func aliceInBrowser() connectors.Caller {
	return connectors.Caller{
		Principal: authz.Principal{ID: "alice", Email: "alice@example.com", Groups: []string{"sales"}},
		Roles:     []authz.Role{authz.RoleMember},
	}
}

// changeOf is a change of the existing job id at version, as planned.
func changeOf(id string, version int64) func(*connectors.JobPlanned) {
	return func(p *connectors.JobPlanned) { p.Creates, p.ID, p.Version = false, id, version }
}

// A coding agent may not propose a job whose template gives its runs an
// API token, with deploy rights or without (spec, Q48): 403, and nothing
// is planned. The person may, with their own token, and so may an agent
// they trust, as on the jobs routes. Approving checks it again with the
// proposing agent's trust as the plan recorded it.
func TestOnlyAPersonOrATrustedAgentProposesAJobWhoseRunsGetAnAPIToken(t *testing.T) {
	t.Parallel()
	trusted := piAgent()
	trusted.Trusted = true
	personal := piAgent()
	personal.Token = token.Token{ID: "t-alice", Owner: "alice", Scope: token.ScopePropose}
	personal.Agent, personal.AgentApp, personal.Frames = "", false, false
	needsPerson := reasons.Msg(reasons.MsgJobPlanAgentAPIToken, "lab")
	for _, tc := range []struct {
		name     string
		caller   connectors.Caller
		apiToken bool
		// stored changes the plan as stored before it is approved.
		stored  func(*actions.Proposal)
		planMsg string // the refusal of planning; "" when it plans
		msg     string // the refusal of approving; "" when it writes
	}{
		{name: "a coding agent", caller: piAgent(), apiToken: true, planMsg: needsPerson},
		{name: "a coding agent, on a template whose runs get none", caller: piAgent()},
		{name: "an agent its owner trusts", caller: trusted, apiToken: true},
		{name: "the person's own token", caller: personal, apiToken: true},
		{name: "a plan recording an agent that was not trusted", caller: trusted, apiToken: true,
			stored: func(p *actions.Proposal) { p.Params["agentTrusted"] = "false" }, msg: needsPerson},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			planned := scheduled()
			planned.APIToken = tc.apiToken
			w := &jobWriter{planned: planned}
			b := planBroker(t, &orgRules{}, nil)
			pl, err := jobAction(b, tc.caller, w, true).Plan(ctx, jobProposalOf(`[]`, "github__get_file_contents"))
			if tc.planMsg != "" {
				r := refused(t, err)
				if r.Kind != broker.RefusedForbidden || r.Message != tc.planMsg {
					t.Errorf("refused %v %q, want 403 %q", r.Kind, r.Message, tc.planMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			p := pl.Proposal
			if tc.stored != nil {
				tc.stored(&p)
			}
			err = jobAction(b, aliceInBrowser(), w, true).Apply(ctx, p)
			if tc.msg == "" {
				if err != nil || len(w.applied) != 1 {
					t.Fatalf("approve: %v, applied %d times", err, len(w.applied))
				}
				return
			}
			r := refused(t, err)
			if r.Kind != broker.RefusedForbidden || r.Message != tc.msg {
				t.Errorf("refused %v %q, want 403 %q", r.Kind, r.Message, tc.msg)
			}
			if len(w.applied) != 0 {
				t.Errorf("wrote %+v", w.applied)
			}
		})
	}
}

// Approving a job plan writes, through the jobs API, the job as proposed
// with the grant the owner approved: the calls with their stored
// connectors' ids, addresses and modes, the template uses and Tapas's words
// for them, the derived examples, the plan, the owner approving and when,
// the proposing agent by short name and app (the MadeBy mark and the
// rules' agent, Q46, Q61), and the owner's email now (Q47). Before writing
// it asks the jobs form again and the org rules about every allowed
// example as a run would, now under the plan's id.
func TestApprovingAJobPlanWritesTheJobWithItsGrant(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		planned func() connectors.JobPlanned
		// session is the owner's browser session as it approves.
		session func() connectors.Caller
		// org decides for the org rules; nil allows every call.
		org func(policy.Input) policy.Decision
	}{
		{"a new job", scheduled, aliceInBrowser, nil},
		{"a change of an existing job", func() connectors.JobPlanned {
			p := scheduled()
			p.Creates, p.Version, p.ID = false, 7, "job-1"
			return p
		}, aliceInBrowser, nil},
		// A hold at propose passes, at approval as when proposed (Q84).
		{"org rules that hold the call at propose", scheduled, aliceInBrowser, func(in policy.Input) policy.Decision {
			if in.Phase == policy.PhasePropose && in.Where.Tool == "create_branch" {
				return policy.Decision{Effect: policy.RequireApproval, Reason: "Writes need a person."}
			}
			return policy.Decision{Effect: policy.Allow}
		}},
		// The grant copies the owner's email from their row, which GrantVoid
		// compares, not from a session that began before it changed (Q47).
		{"approved in a session older than the owner's email", scheduled, func() connectors.Caller {
			c := aliceInBrowser()
			c.Principal.Email = "alice@old.example.com"
			return c
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			org := &orgRules{decide: tc.org}
			b := planBroker(t, org, nil)
			w := &jobWriter{planned: tc.planned()}
			p := jobProposalOf("["+repoRule+"]", "github__create_branch", "github__get_file_contents")
			pl, err := jobAction(b, piAgent(), w, true).Plan(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			proposed := len(org.asked())
			svc := &plans.Service{DB: storetest.New(t)}
			stored, err := svc.Create(ctx, "alice", plans.SourcePalette, plans.Requester{}, pl)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Approve(ctx, model.Actor{Person: "alice"}, "alice", stored.ID, plans.Audit{},
				jobAction(b, tc.session(), w, true).Apply); err != nil {
				t.Fatal(err)
			}
			if len(w.asked) != 2 || w.asked[1] != `nightly {"displayName":"Nightly","command":"python sync.py"}` {
				t.Errorf("jobs form asked %q, want it asked again with the plan's job", w.asked)
			}
			if len(w.applied) != 1 {
				t.Fatalf("applied %d times", len(w.applied))
			}
			got := w.applied[0]
			if got.target != "nightly" || got.body != `{"displayName":"Nightly","command":"python sync.py"}` || !got.pin.Equal(tc.planned().Pin()) {
				t.Errorf("applied %q %s pinned %+v", got.target, got.body, got.pin)
			}
			g := got.grant
			wantCalls := []model.JobConnectorCall{
				{Tool: "github__create_branch", ConnectorID: "conn-gh", ConnectorURL: "https://gh.example/mcp", Mode: "write"},
				{Tool: "github__get_file_contents", ConnectorID: "conn-gh", ConnectorURL: "https://gh.example/mcp", Mode: "read"},
			}
			if !reflect.DeepEqual(g.Calls, wantCalls) {
				t.Errorf("calls %+v", g.Calls)
			}
			if len(g.Rules) != 1 || g.Rules[0].Template != "repo-in-orgs" ||
				string(g.Rules[0].Params) != `{"tool":"github__create_branch","orgs":["nebari-dev"]}` {
				t.Errorf("rules %+v", g.Rules)
			}
			if len(g.Described) != 1 || g.Described[0].Template != "repo-in-orgs" || g.Described[0].Title != pl.Job.Rules[0].Title ||
				g.Described[0].Description != pl.Job.Rules[0].Description {
				t.Errorf("described %+v, planned %+v", g.Described, pl.Job.Rules)
			}
			wantExamples := []model.JobRuleExample{
				{Title: "A call on nebari-dev/example-repo", Tool: "github__create_branch", Arguments: json.RawMessage(`{"owner":"nebari-dev","repo":"example-repo"}`), Expect: "allowed"},
				{Title: "A call on someone-else/example-repo", Tool: "github__create_branch", Arguments: json.RawMessage(`{"owner":"someone-else","repo":"example-repo"}`), Expect: "denied"},
			}
			if !reflect.DeepEqual(g.Examples, wantExamples) {
				t.Errorf("examples %+v", g.Examples)
			}
			if g.Plan != plans.StoredID(stored.ID) || g.ApprovedBy != "alice" || !g.ApprovedAt.Equal(approvedAt) ||
				g.ProposedBy != "pi" || g.ProposedByName != "pi-agent-1" || g.OwnerEmail != "alice@example.com" || g.RunsDigest != "digest-1" {
				t.Errorf("grant %+v", g)
			}
			if err := g.Validate(); err != nil {
				t.Errorf("the grant is not one the store takes: %v", err)
			}
			var examples int
			for _, in := range org.asked()[proposed:] {
				if in.Phase == policy.PhasePropose {
					if in.Agent != (policy.Agent{Name: "pi", App: "pi-agent-1", Token: "t-pi"}) || in.Grant != nil || in.Approval != nil {
						t.Errorf("asked again at propose with %+v", in)
					}
					continue
				}
				examples++
				if !reflect.DeepEqual(in.Grant, &policy.Grant{Plan: plans.StoredID(stored.ID), By: "alice"}) ||
					in.Agent != (policy.Agent{Name: "pi", App: "pi-agent-1"}) || in.Who.Email != "alice@example.com" {
					t.Errorf("example asked with grant %+v, agent %+v, who %+v", in.Grant, in.Agent, in.Who)
				}
			}
			if examples != 2 { // the allowed example, as scheduled and as run on demand
				t.Errorf("org rules asked about %d examples at approval, want 2", examples)
			}
		})
	}
}

// Approving repeats every check of proposing, as the owner with the agent
// that proposed it, and compares what the plan pinned: whatever changed
// since, or no longer holds, refuses with what planning would answer, or
// 409 (changed) for the job's version (Q50) or a listed connector's id,
// address or the admin's mode. Nothing is written.
func TestApprovingAJobPlanRefusesWhatChangedSinceItWasProposed(t *testing.T) {
	t.Parallel()
	callRefused := func(name, why string) string { return reasons.Msg(reasons.MsgJobPlanCallRefused, name, why) }
	changed := func(name string) string { return callRefused(name, reasons.Msg(reasons.MsgConnectorCallChanged)) }
	type world struct {
		conns     jobConns
		conn      connections
		org       *orgRules
		w         *jobWriter
		p         *actions.Proposal
		caller    *connectors.Caller
		off       bool
		plansOff  bool
		supported bool
	}
	formRefusal := &formRefused{status: 422}
	for _, tc := range []struct {
		name   string
		calls  []string
		rules  string
		plan   func(*connectors.JobPlanned) // the job as planned, when not scheduled()
		change func(*world)
		kind   broker.Refused
		msg    string
		err    error // the jobs routes' own refusal, passed on as it is
	}{
		{name: "the job's version moved", change: func(w *world) { w.w.planned.Version = 8 },
			kind: broker.RefusedChanged, msg: reasons.Msg(reasons.MsgJobChanged)},
		{name: "a job of that name was made since", change: func(w *world) { w.w.planned.Creates, w.w.planned.Version = false, 1 },
			kind: broker.RefusedChanged, msg: reasons.Msg(reasons.MsgJobChanged)},
		{name: "another job now has the planned job's name, at its version", plan: changeOf("job-1", 1),
			change: func(w *world) { w.w.planned.ID = "job-2" },
			kind:   broker.RefusedChanged, msg: reasons.Msg(reasons.MsgJobChanged)},
		{name: "the job would now run something else", change: func(w *world) { w.w.planned.RunsDigest = "digest-2" },
			kind: broker.RefusedChanged, msg: reasons.Msg(reasons.MsgJobChanged)},
		{name: "the job would now bind another secret", change: func(w *world) { w.w.planned.Secrets = []string{"gh-token", "db-password"} },
			kind: broker.RefusedChanged, msg: reasons.Msg(reasons.MsgJobChanged)},
		{name: "the template now gives the job's runs an API token", change: func(w *world) { w.w.planned.APIToken = true },
			kind: broker.RefusedChanged, msg: reasons.Msg(reasons.MsgJobChanged)},
		{name: "the jobs form now refuses the job", change: func(w *world) { w.w.err = formRefusal }, err: formRefusal},
		{name: "a connector moved to another address", change: func(w *world) {
			c := w.conns["github"]
			c.URL = "https://elsewhere.example/mcp"
			w.conns["github"] = c
		}, kind: broker.RefusedChanged, msg: changed("github__create_branch")},
		{name: "a connector made again under the same name", change: func(w *world) {
			c := w.conns["github"]
			c.ID = "conn-gh-2"
			w.conns["github"] = c
			w.conn["conn-gh-2"] = true
		}, kind: broker.RefusedChanged, msg: changed("github__create_branch")},
		{name: "an admin made a listed read tool a write", change: func(w *world) {
			c := w.conns["github"]
			c.ToolModes = map[string]connectors.ToolMode{"create_branch": connectors.ToolWrite, "get_file_contents": connectors.ToolWrite}
			w.conns["github"] = c
		}, kind: broker.RefusedChanged, msg: changed("github__get_file_contents")},
		{name: "an admin turned a listed tool off", change: func(w *world) {
			c := w.conns["github"]
			c.ToolModes = map[string]connectors.ToolMode{"create_branch": connectors.ToolWrite, "get_file_contents": connectors.ToolOff}
			w.conns["github"] = c
		}, kind: broker.RefusedNotFound, msg: callRefused("github__get_file_contents", reasons.Msg(reasons.MsgConnectorToolNotFound))},
		{name: "a listed connector was deleted", change: func(w *world) { delete(w.conns, "github") },
			kind: broker.RefusedNotFound, msg: callRefused("github__create_branch", reasons.Msg(reasons.MsgConnectorToolNotFound))},
		{name: "the owner disconnected a listed connector", change: func(w *world) { delete(w.conn, ghConn.ID) },
			kind: broker.RefusedNotConnected,
			msg:  callRefused("github__create_branch", reasons.Msg(reasons.MsgConnectorNotConnected, "GitHub", "https://tapas.example.org/settings/connections"))},
		{name: "the org rules now deny the proposing agent the call", change: func(w *world) {
			w.org.decide = func(in policy.Input) policy.Decision {
				if in.Phase == policy.PhasePropose && in.Agent.App == "pi-agent-1" && in.Where.Tool == "create_branch" {
					return policy.Decision{Effect: policy.Deny, Reason: "pi may not have GitHub writes approved."}
				}
				return policy.Decision{Effect: policy.Allow}
			}
		}, kind: broker.RefusedForbidden,
			msg: callRefused("github__create_branch", reasons.Msg(reasons.MsgConnectorDeniedByPolicy, "pi may not have GitHub writes approved"))},
		{name: "the org rules now deny an allowed example", change: func(w *world) {
			w.org.decide = func(in policy.Input) policy.Decision {
				if in.Grant != nil && in.Run.Trigger == "schedule" {
					return policy.Decision{Effect: policy.Deny, Reason: "No scheduled writes."}
				}
				return policy.Decision{Effect: policy.Allow}
			}
		}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleDenied, "A call on nebari-dev/example-repo", "github__create_branch", "No scheduled writes")},
		{name: "the org rules now deny an allowed example run on demand", change: func(w *world) {
			w.org.decide = func(in policy.Input) policy.Decision {
				if in.Grant != nil && in.Run.Trigger == "manual" {
					return policy.Decision{Effect: policy.Deny, Reason: "No writes on demand."}
				}
				return policy.Decision{Effect: policy.Allow}
			}
		}, kind: broker.RefusedRejected,
			msg: reasons.Msg(reasons.MsgJobPlanExampleDeniedOnDemand, "A call on nebari-dev/example-repo", "github__create_branch", "No writes on demand")},
		{name: "the org rules fail", change: func(w *world) {
			w.org.fail = func(policy.Input) error { return errors.New("opa timed out") }
		}, kind: broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},
		{name: "another person approves", change: func(w *world) {
			c := aliceInBrowser()
			c.Principal.ID = "bob"
			w.caller = &c
		}, kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgJobPlanOwnerOnly)},
		{name: "the owner approves with a token", change: func(w *world) {
			c := aliceInBrowser()
			c.Token = token.Token{ID: "t-alice", Owner: "alice", Scope: token.ScopeReadWrite}
			w.caller = &c
		}, kind: broker.RefusedForbidden, msg: reasons.Msg(reasons.MsgPlanSessionOnly)},
		{name: "jobs no longer run on Kubernetes", change: func(w *world) { w.supported = false },
			kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgJobPlanUnsupported)},
		{name: "connectors were turned off", change: func(w *world) { w.off = true },
			kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgConnectorsOff)},
		{name: "job plans were turned off", change: func(w *world) { w.plansOff = true },
			kind: broker.RefusedUnsupported, msg: reasons.Msg(reasons.MsgJobPlansOff)},

		{name: "a plan whose pins name other tools than its calls", change: func(w *world) {
			w.p.Params["pins"] = `[{"tool":"github__get_file_contents","connectorId":"conn-gh","connectorUrl":"https://gh.example/mcp","mode":"read"},` +
				`{"tool":"github__create_branch","connectorId":"conn-gh","connectorUrl":"https://gh.example/mcp","mode":"write"}]`
		}, kind: broker.RefusedChanged, msg: changed("github__create_branch")},
		{name: "a plan pinning fewer calls than it lists", change: func(w *world) {
			w.p.Params["pins"] = `[{"tool":"github__create_branch","connectorId":"conn-gh","connectorUrl":"https://gh.example/mcp","mode":"write"}]`
		}, kind: broker.RefusedChanged, msg: changed("github__create_branch")},
		{name: "a plan listing a Frames tool with its pin", calls: []string{"github__get_file_contents"}, rules: `[]`, change: func(w *world) {
			w.p.Params["job"] = `{"job":{"displayName":"Nightly","command":"python sync.py"},"calls":["frames__list_frames"],"rules":[]}`
			w.p.Params["pins"] = `[{"tool":"frames__list_frames","connectorId":"builtin-frames","connectorUrl":"https://frames.example/mcp","mode":"read"}]`
		}, kind: broker.RefusedRejected, msg: reasons.Msg(reasons.MsgJobPlanFramesTool, "frames__list_frames")},
		{name: "a plan whose job param is not strict", change: func(w *world) {
			w.p.Params["job"] = `{"job":{"displayName":"Nightly"},"Calls":["github__create_branch","github__get_file_contents"],"rules":[]}`
		}, kind: broker.RefusedRejected, msg: jobBody(reasons.MsgJobPlanBodyField, "Calls")},
		{name: "a plan whose agent cannot be read", change: func(w *world) { w.p.Params["agent"] = `not json` },
			kind: broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},
		{name: "a plan whose job pin cannot be read", change: func(w *world) { w.p.Params["jobPin"] = `{"version": "seven"}` },
			kind: broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},
		{name: "a plan whose agent's trust cannot be read", change: func(w *world) { w.p.Params["agentTrusted"] = `` },
			kind: broker.RefusedUnavailable, msg: reasons.Msg(reasons.MsgServerError)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls, rules := tc.calls, tc.rules
			if calls == nil {
				calls, rules = []string{"github__create_branch", "github__get_file_contents"}, "["+repoRule+"]"
			}
			wd := &world{conns: jobConnsOf(), conn: connectionsOf(), org: &orgRules{}, supported: true}
			planned := scheduled()
			if tc.plan != nil {
				tc.plan(&planned)
			}
			wd.w = &jobWriter{planned: planned}
			b := planBrokerOver(t, wd.conns, wd.conn, wd.org, nil)
			pl, err := jobAction(b, piAgent(), wd.w, true).Plan(ctx, jobProposalOf(rules, calls...))
			if err != nil {
				t.Fatal(err)
			}
			p := pl.Proposal
			wd.p = &p
			tc.change(wd)
			caller := aliceInBrowser()
			if wd.caller != nil {
				caller = *wd.caller
			}
			if wd.off {
				b = nil
			}
			err = jobActionWith(b, caller, wd.w, broker.JobActionOptions{Supported: wd.supported, Enabled: !wd.plansOff}).Apply(ctx, p)
			if len(wd.w.applied) != 0 {
				t.Errorf("wrote %+v", wd.w.applied)
			}
			if tc.err != nil {
				if err != tc.err {
					t.Fatalf("err %v, want the jobs routes' own %v", err, tc.err)
				}
				return
			}
			r := refused(t, err)
			if r.Kind != tc.kind || r.Message != tc.msg {
				t.Errorf("refused %v %q\nwant    %v %q", r.Kind, r.Message, tc.kind, tc.msg)
			}
		})
	}
}

// What the jobs API answers when it writes is the approval's answer: the
// store's own refusal (a job changed in the moment between the checks and
// the write) reaches the owner as the jobs routes word it.
func TestApprovingAJobPlanAnswersWhatTheJobsAPIAnswers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"written", nil},
		{"refused by the jobs API", &formRefused{status: 409}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := planBroker(t, &orgRules{}, nil)
			w := &jobWriter{planned: scheduled(), applyErr: tc.err}
			pl, err := jobAction(b, piAgent(), w, true).Plan(ctx, jobProposalOf(`[]`, "github__get_file_contents"))
			if err != nil {
				t.Fatal(err)
			}
			if err := jobAction(b, aliceInBrowser(), w, true).Apply(ctx, pl.Proposal); err != tc.err {
				t.Fatalf("err %v, want %v", err, tc.err)
			}
			if len(w.applied) != 1 {
				t.Fatalf("applied %d times", len(w.applied))
			}
		})
	}
}

// shippedEmailRules is the org policy engine Tapas runs, loaded with the
// shipped deploy/policy/examples/email.rego alone, read from disk.
func shippedEmailRules(t *testing.T) *opa.Engine {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "policy", "examples", "email.rego"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "email.rego"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	e := opa.New(opa.Config{Dir: dir})
	if err := e.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	return e
}

// The shipped email.rego holds a Gmail send at propose (no approval, no
// grant), so the hold must not refuse a job (Q84): a job listing
// gmail__send_message with recipient-is-owner is planned, its derived
// example to the owner is allowed by those rules as a run would ask it, and
// each example to another address stays denied.
func TestPlanningAJobUnderTheShippedEmailRules(t *testing.T) {
	t.Parallel()
	org := shippedEmailRules(t)
	propose := policy.Input{
		Checkpoint: policy.CheckpointToolCall, Phase: policy.PhasePropose,
		Who: policy.Who{Person: "alice"}, Where: policy.Where{Connector: "gmail", Tool: "send_message", Mode: "write"},
		What: policy.What{Arguments: json.RawMessage(`{}`)},
	}
	if d := policy.Evaluate(ctx, org, propose); d.Effect != policy.RequireApproval {
		t.Fatalf("the shipped rules decide a send at propose %+v, want a hold", d)
	}
	pl, err := jobAction(planBroker(t, org, nil), piAgent(), &jobWriter{planned: scheduled()}, true).
		Plan(ctx, jobProposalOf("["+ownerRule+"]", "gmail__send_message"))
	if err != nil {
		t.Fatalf("the plan was refused: %v", err)
	}
	if len(pl.Job.Examples) != 4 {
		t.Fatalf("examples %+v", pl.Job.Examples)
	}
	for _, tc := range pl.Job.Examples {
		t.Run(tc.Title, func(t *testing.T) {
			t.Parallel()
			want := policy.Allow
			if tc.Title != "Mail to the job's owner" {
				want = policy.Deny
			}
			if tc.Expect != map[policy.Effect]string{policy.Allow: "allowed", policy.Deny: "denied"}[want] {
				t.Errorf("labelled %q", tc.Expect)
			}
			for _, trigger := range []string{"schedule", "manual"} {
				in := policy.Input{
					Checkpoint: policy.CheckpointToolCall, Phase: policy.PhaseApply,
					Who:   policy.Who{Person: "alice", Email: "alice@example.com", Groups: []string{"sales"}},
					Agent: policy.Agent{Name: "pi", App: "pi-agent-1"},
					Where: policy.Where{Connector: "gmail", Tool: "send_message", Mode: "write"},
					What:  policy.What{Arguments: tc.Arguments},
					Grant: &policy.Grant{By: "alice"}, Job: &policy.Job{Name: "nightly"},
					Run: &policy.Run{Trigger: trigger, Calls: tc.Calls},
				}
				if d := policy.Evaluate(ctx, org, in); d.Effect != want {
					t.Errorf("%s run: the shipped rules decide %+v, want %s", trigger, d, want)
				}
			}
		})
	}
}

// A proposal spends its proposer's limit (JobActionOptions.Throttle) only
// once every check of who proposes has passed: a caller refused for who
// they are, or a proposal while job plans are off, never spends it. A
// proposal the limit holds is answered with the limit's own error, and
// nothing else is checked.
func TestOnlyAProposalFromACallerWhoMayProposeSpendsTheLimit(t *testing.T) {
	t.Parallel()
	held := errors.New("too often")
	agentWithout := func(fn func(*connectors.Caller)) connectors.Caller {
		c := piAgent()
		fn(&c)
		return c
	}
	for _, tc := range []struct {
		name      string
		caller    connectors.Caller
		owner     string
		plansOff  bool
		supported bool
		limitErr  error
		spends    bool
		want      error // nil: a refusal with msg
		msg       string
		plannedOK bool
	}{
		{name: "a coding agent's token spends it", caller: piAgent(), supported: true, spends: true, plannedOK: true},
		{name: "a held proposal is answered by the limit", caller: piAgent(), supported: true, limitErr: held, spends: true, want: held},
		{name: "a browser session does not", caller: agentWithout(func(c *connectors.Caller) { c.Token, c.Agent, c.AgentApp = token.Token{}, "", false }),
			supported: true, msg: reasons.Msg(reasons.MsgConnectorForAgents)},
		{name: "an app's token that is no coding agent's does not", caller: agentWithout(func(c *connectors.Caller) { c.Agent, c.AgentApp = "", false }),
			supported: true, msg: reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{name: "a job's own API token does not", caller: agentWithout(func(c *connectors.Caller) {
			c.Token, c.Agent, c.AgentApp = token.Token{ID: "t-job", Owner: "alice", Scope: token.ScopeReadWrite, Job: "job-1"}, "", false
		}), supported: true, msg: reasons.Msg(reasons.MsgJobPlanTokenRefused)},
		{name: "a proposal for another person's job does not", caller: piAgent(), owner: "bob", supported: true, msg: reasons.Msg(reasons.MsgJobPlanOwnerOnly)},
		{name: "a platform whose jobs are not on Kubernetes does not", caller: piAgent(), msg: reasons.Msg(reasons.MsgJobPlanUnsupported)},
		{name: "a proposal while job plans are off does not", caller: piAgent(), plansOff: true, supported: true, msg: reasons.Msg(reasons.MsgJobPlansOff)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spent := 0
			o := broker.JobActionOptions{Supported: tc.supported, Enabled: !tc.plansOff, Throttle: func(context.Context) error {
				spent++
				return tc.limitErr
			}}
			w := &jobWriter{planned: scheduled()}
			p := jobProposalOf(`[]`, "github__get_file_contents")
			p.Owner = tc.owner
			_, err := jobActionWith(planBroker(t, &orgRules{}, nil), tc.caller, w, o).Plan(ctx, p)
			if got := spent > 0; got != tc.spends || spent > 1 {
				t.Fatalf("limit spent %d times, want spent %v", spent, tc.spends)
			}
			switch {
			case tc.plannedOK:
				if err != nil {
					t.Fatalf("plan: %v", err)
				}
			case tc.want != nil:
				if err != tc.want {
					t.Fatalf("err %v, want %v", err, tc.want)
				}
				if len(w.asked) != 0 {
					t.Fatalf("a held proposal was checked further: %v", w.asked)
				}
			default:
				if r := refused(t, err); r.Message != tc.msg {
					t.Fatalf("message %q, want %q", r.Message, tc.msg)
				}
			}
		})
	}
}

// A decided plan about an existing job records the job's ID, which its
// exported event has as object.id; a plan that makes a job records none.
func TestAJobPlanIsAuditedWithTheJobsID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		planned func() connectors.JobPlanned
		want    string
	}{
		{"a change of an existing job", func() connectors.JobPlanned {
			p := scheduled()
			p.Creates, p.Version, p.ID = false, 7, "job-1"
			return p
		}, "job-1"},
		{"a new job", scheduled, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := planBroker(t, &orgRules{}, nil)
			pl, err := jobAction(b, piAgent(), &jobWriter{planned: tc.planned()}, true).
				Plan(ctx, jobProposalOf("["+repoRule+"]", "github__create_branch", "github__get_file_contents"))
			if err != nil {
				t.Fatal(err)
			}
			got := jobAction(b, aliceInBrowser(), &jobWriter{}, true).PlanAudit(pl.Proposal)
			if got.Kind != "job" || got.Name != "nightly" || got.Owner != "alice" || got.ID != tc.want {
				t.Errorf("audit %+v, want job nightly of alice with ID %q", got, tc.want)
			}
			ev := audit.Translate(audit.Row{ID: "e1", Action: "ActionApplied", At: time.Now(), Allowed: true, Via: "session",
				ObjectKind: got.Kind, ObjectName: got.Name, ObjectID: got.ID})
			if ev.ObjectID != tc.want {
				t.Errorf("exported object.id %q, want %q", ev.ObjectID, tc.want)
			}
		})
	}
	// A pin that cannot be read whole names no job, though it has an id.
	p := actions.Proposal{Action: actions.JobConnectors, Target: "nightly", Owner: "alice", Params: map[string]string{"jobPin": `{"id": "job-1", "version": "seven"}`}}
	if got := jobAction(planBroker(t, &orgRules{}, nil), aliceInBrowser(), &jobWriter{}, true).PlanAudit(p); got.ID != "" {
		t.Errorf("audit of an unreadable pin %+v, want no ID", got)
	}
}
