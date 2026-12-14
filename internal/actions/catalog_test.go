package actions_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nebari-dev/javo/internal/actions"
)

type stub struct{ info actions.Info }

func (s stub) Info() actions.Info { return s.info }
func (s stub) Plan(_ context.Context, p actions.Proposal) (actions.Planned, error) {
	return actions.Planned{Proposal: p}, nil
}
func (s stub) Apply(context.Context, actions.Proposal) error { return nil }

// A hidden action is left out of what agents and models are told they may
// propose (so no propose tool is made for it), but a proposal naming it is
// still planned and approved like any other.
func TestHiddenActionsAreNotDescribedButStillPlanned(t *testing.T) {
	c := actions.NewCatalog(stub{actions.Info{ID: "restart"}}, stub{actions.Info{ID: "connector-call", Hidden: true}})
	got := c.Describe()
	if len(got) != 1 || got[0].ID != "restart" {
		t.Fatalf("described %+v", got)
	}
	if _, ok := c.Get("connector-call"); !ok {
		t.Fatal("hidden action not found")
	}
	if _, err := c.Plan(context.Background(), actions.Proposal{Action: "connector-call"}); err != nil {
		t.Fatal(err)
	}
}

// Only a job-connectors plan carries a job: every other action's plan
// marshals with no job key at all, so existing readers of a plan's JSON
// (the approvals page, stored plan bodies) see what they saw before.
func TestPlannedHasAJobKeyOnlyWhenItCarriesAJob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		planned actions.Planned
		want    bool
	}{
		{"an app action", actions.Planned{Proposal: actions.Proposal{Action: actions.Restart, Target: "lab"}, Summary: "Restart lab"}, false},
		{"a connector call", actions.Planned{Proposal: actions.Proposal{Action: actions.ConnectorCall, Target: "fake__post"},
			Changes: []actions.Change{{Field: "text", To: `"hi"`}}}, false},
		{"a job-connectors plan", actions.Planned{Proposal: actions.Proposal{Action: actions.JobConnectors, Target: "nightly"},
			Job: &actions.JobPlan{Creates: true, RunsAs: "alice", Command: "python sync.py"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, err := json.Marshal(tc.planned)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if _, ok := got["job"]; ok != tc.want {
				t.Errorf("job key present = %v, want %v: %s", ok, tc.want, b)
			}
		})
	}
}

// The approval page reads a job plan by these names; an on-demand job with
// no secrets leaves schedule and secrets out.
func TestJobPlanMarshalsByItsFieldNames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		plan actions.JobPlan
		want string
	}{
		{"a scheduled job with a secret", actions.JobPlan{
			Creates: true, RunsAs: "alice", Template: "lab", Schedule: "0 6 * * * UTC", Command: "python sync.py",
			Secrets:  []string{"token"},
			Calls:    []actions.JobPlanCall{{Connector: "github", ConnectorName: "GitHub", Tool: "github__create_branch", Mode: "write"}},
			Rules:    []actions.JobPlanRule{{Template: "repo-in-orgs", Tool: "github__create_branch", Title: "t", Description: "d"}},
			Examples: []actions.JobPlanExample{{Title: "e", Tool: "github__create_branch", Arguments: json.RawMessage(`{"owner":"x"}`), Calls: 2, Expect: "denied"}},
		}, `{"creates":true,"runsAs":"alice","template":"lab","schedule":"0 6 * * * UTC","command":"python sync.py","secrets":["token"],` +
			`"calls":[{"connector":"github","connectorName":"GitHub","tool":"github__create_branch","mode":"write"}],` +
			`"rules":[{"template":"repo-in-orgs","tool":"github__create_branch","title":"t","description":"d"}],` +
			`"examples":[{"title":"e","tool":"github__create_branch","arguments":{"owner":"x"},"calls":2,"expect":"denied"}]}`},
		{"an on-demand job with no secrets", actions.JobPlan{
			RunsAs: "alice", Template: "lab", Command: "python sync.py",
			Calls:    []actions.JobPlanCall{{Connector: "github", ConnectorName: "GitHub", Tool: "github__get_file_contents", Mode: "read"}},
			Rules:    []actions.JobPlanRule{},
			Examples: []actions.JobPlanExample{},
		}, `{"creates":false,"runsAs":"alice","template":"lab","command":"python sync.py",` +
			`"calls":[{"connector":"github","connectorName":"GitHub","tool":"github__get_file_contents","mode":"read"}],"rules":[],"examples":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, err := json.Marshal(tc.plan)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.want {
				t.Errorf("got  %s\nwant %s", b, tc.want)
			}
		})
	}
}
