package broker_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/model"
)

// planOf is the plan of planned, whose job may write a branch (checked) and
// merge (only counted).
func planOf(t *testing.T, planned connectors.JobPlanned) *actions.JobPlan {
	t.Helper()
	p := jobProposalOf("["+repoRule+", "+mergeCap+"]", "github__create_branch", "github__merge_everything")
	pl, err := jobAction(planBroker(t, &orgRules{}, nil), piAgent(), &jobWriter{planned: planned}, true).Plan(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return pl.Job
}

// The plan carries all of the job for the person who approves it: its
// settings as the jobs API words them, what it could call before, and which
// writes nothing checks.
func TestAJobPlanCarriesAllOfTheJob(t *testing.T) {
	t.Parallel()
	planned := scheduled()
	planned.Creates, planned.DisplayName = false, "Nightly"
	planned.Settings = []actions.Change{{Field: "Schedule", From: "Every day at 05:00 (UTC)", To: "Every day at 06:00 (UTC)"}}
	planned.Unshown = []string{"its schedule"}
	until := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
	planned.Had = &model.JobConnectors{
		Until:     &until,
		Calls:     []model.JobConnectorCall{{Tool: "github__create_branch", ConnectorID: ghConn.ID, ConnectorURL: "https://old.example.com/mcp", Mode: "write"}, {Tool: "gone__post", ConnectorID: "conn-gone", ConnectorURL: "https://gone.example.com/mcp", Mode: "write"}},
		Rules:     []model.JobRuleUse{{Template: "repo-in-orgs", Params: []byte(`{"tool":"github__create_branch","orgs":["other-org"]}`)}},
		Described: []model.JobRule{{Template: "repo-in-orgs", Title: "github__create_branch only in other-org", Description: "d"}},
	}
	job := planOf(t, planned)
	if job.DisplayName != "Nightly" || !slices.Equal(job.Settings, planned.Settings) || !slices.Equal(job.Unshown, planned.Unshown) {
		t.Errorf("job %+v", job)
	}
	if job.Calls[0].Address != ghConn.URL {
		t.Errorf("call %+v does not say where it goes", job.Calls[0])
	}
	if job.Calls[0].Unchecked || !job.Calls[1].Unchecked {
		t.Errorf("calls %+v, want only the merge unchecked", job.Calls)
	}
	want := &actions.JobPlanHad{
		Until: &until,
		Calls: []actions.JobPlanCall{
			{Connector: "github", ConnectorName: "GitHub", Address: "https://old.example.com/mcp", Tool: "github__create_branch", Mode: "write"},
			{Connector: "gone", ConnectorName: "gone", Address: "https://gone.example.com/mcp", Tool: "gone__post", Mode: "write", Unchecked: true},
		},
		Rules: []actions.JobPlanRule{{Template: "repo-in-orgs", Tool: "github__create_branch", Title: "github__create_branch only in other-org", Description: "d"}},
	}
	if !reflect.DeepEqual(job.Had, want) {
		t.Errorf("had %+v\nwant %+v", job.Had, want)
	}
}

// Every field of a planned job reaches the plan that is shown, or is named
// here as one that only applying it compares. A field added later fails this
// test, and until it is named the plan says that it does not show it all.
func TestEveryFieldOfAPlannedJobIsShownOrSaidNotToBe(t *testing.T) {
	t.Parallel()
	pinned := []string{"ID", "Version", "RunsDigest", "OwnerEmail", // connectors.JobPin and the grant
		"APIToken", "Size", "Namespace"} // also in JobPin; Settings says them in words
	named := []string{"Name"} // the plan's own TargetName and Summary
	base := planOf(t, scheduled())
	typ := reflect.TypeFor[connectors.JobPlanned]()
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		if slices.Contains(pinned, name) || slices.Contains(named, name) {
			continue
		}
		planned := scheduled()
		switch f := reflect.ValueOf(&planned).Elem().Field(i); f.Kind() {
		case reflect.String:
			f.SetString(f.String() + "x")
		case reflect.Bool:
			f.SetBool(!f.Bool())
		case reflect.Slice:
			f.Set(reflect.Append(f, reflect.Zero(f.Type().Elem())))
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		default:
			t.Fatalf("%s: say here how it changes", name)
		}
		if reflect.DeepEqual(planOf(t, planned), base) {
			t.Errorf("%s of a planned job is neither shown nor said not to be", name)
		}
	}
	if len(base.Unshown) != 0 {
		t.Errorf("a job with nothing unusual is not shown whole: %s", strings.Join(base.Unshown, ", "))
	}
}
