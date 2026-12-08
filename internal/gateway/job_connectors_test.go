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
	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/registry"
	"github.com/nebari-dev/javo/internal/connectors/vault"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// grantFixture is the agent fixture with connectors on: "fake", which
// everyone may use, its search and list reads and its post a write, and
// "sales", which only the sales group may use.
type grantFixture struct {
	agentFixture
	fake connectors.Connector
}

func newGrantFixture(t *testing.T) grantFixture {
	t.Helper()
	f := newAgentFixtureWith(t, true, apitest.Options{Connectors: true})
	add := func(slug string, groups []string) connectors.Connector {
		c, err := f.Connectors.Create(context.Background(), model.Actor{Person: "admin"}, registry.Input{
			Slug: slug, Name: strings.ToUpper(slug[:1]) + slug[1:], URL: "https://mcp.example.org/" + slug, Enabled: true, AllowedGroups: groups,
			ToolModes: map[string]connectors.ToolMode{"search": connectors.ToolRead, "list": connectors.ToolRead, "post": connectors.ToolWrite},
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	fake := add("fake", []string{"*"})
	add("sales", []string{"sales"})
	return grantFixture{agentFixture: f, fake: fake}
}

// grantJSON is a job's connector as GET /api/jobs/{name} shows it.
type grantJSON struct {
	Connector, Name, Status string
	Tools                   []string
}

func (f grantFixture) grantOf(t *testing.T, job string) []grantJSON {
	t.Helper()
	w := f.Do("GET", "/api/jobs/"+job, "", f.alice)
	wantCode(t, "get "+job, w, http.StatusOK)
	return apitest.Decode[struct{ Connectors []grantJSON }](t, w).Connectors
}

func (f grantFixture) stored(t *testing.T, job string) model.Job {
	t.Helper()
	j, err := f.Db.Jobs().GetByOwnerName(context.Background(), apitest.LocalAlice(), job)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func wantTitle(t *testing.T, what string, w *httptest.ResponseRecorder, code int, title string) {
	t.Helper()
	if w.Code != code || apitest.Decode[apitest.Problem](t, w).Title != title {
		t.Fatalf("%s: %d %s, want %d %q", what, w.Code, w.Body, code, title)
	}
}

const searchGrant = `{"connectors":[{"connector":"fake","tools":["search","list","search"]}]}`

// The owner grants their job read tools, in the browser or with a personal
// token: the tools are kept sorted, once each, and the job page shows them
// with the owner's connection to each connector.
func TestTheOwnerGrantsAJobReadTools(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	w := f.Do("PUT", "/api/jobs/plainjob/connectors", searchGrant, f.alice)
	wantCode(t, "grant", w, http.StatusOK)
	want := []grantJSON{{Connector: "fake", Name: "Fake", Status: "not_connected", Tools: []string{"list", "search"}}}
	if got := apitest.Decode[struct{ Connectors []grantJSON }](t, w).Connectors; !slices.EqualFunc(got, want, sameGrant) {
		t.Fatalf("answer %+v", got)
	}
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 1 || got[0].Connector != "fake" || !slices.Equal(got[0].Tools, []string{"list", "search"}) {
		t.Fatalf("stored %+v", got)
	}

	tok := f.NewToken(f.alice, `{"name":"mine","scope":"read-write"}`).Token
	w = f.Bearer("PUT", "/api/jobs/plainjob/connectors", `{"connectors":[]}`, tok, nil)
	wantCode(t, "clear with a personal token", w, http.StatusOK)
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 0 {
		t.Fatalf("after clearing %+v", got)
	}
}

func sameGrant(a, b grantJSON) bool {
	return a.Connector == b.Connector && a.Name == b.Name && a.Status == b.Status && slices.Equal(a.Tools, b.Tools)
}

// A grant names only read tools of connectors the owner may use: a write,
// an unknown tool, a connector they may not use and one that does not
// exist are refused, the last two alike.
func TestAJobIsGrantedOnlyReadToolsOfUsableConnectors(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	notFound := reasons.Msg(reasons.MsgConnectorNotFound)
	for _, c := range []struct{ what, body, field, msg string }{
		{"a write", `{"connectors":[{"connector":"fake","tools":["post"]}]}`, "connectors[0].tools[0]", reasons.Msg(reasons.MsgJobGrantToolNotRead, "post", "fake")},
		{"an unknown tool", `{"connectors":[{"connector":"fake","tools":["search","nope"]}]}`, "connectors[0].tools[1]", reasons.Msg(reasons.MsgJobGrantToolNotRead, "nope", "fake")},
		{"a connector for another group", `{"connectors":[{"connector":"sales","tools":["search"]}]}`, "connectors[0].connector", notFound},
		{"no such connector", `{"connectors":[{"connector":"ghost","tools":["search"]}]}`, "connectors[0].connector", notFound},
		{"a connector twice", `{"connectors":[{"connector":"fake","tools":["search"]},{"connector":"fake","tools":["list"]}]}`, "connectors[1].connector", reasons.Msg(reasons.MsgJobGrantRepeated, "fake")},
		{"no tools", `{"connectors":[{"connector":"fake","tools":[]}]}`, "connectors[0].tools", reasons.Msg(reasons.MsgJobGrantNoTools, "fake")},
	} {
		w := f.Do("PUT", "/api/jobs/plainjob/connectors", c.body, f.alice)
		p := apitest.Decode[apitest.Problem](t, w)
		if w.Code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != "body."+c.field || p.Errors[0].Message != c.msg {
			t.Fatalf("%s: %d %s", c.what, w.Code, w.Body)
		}
	}
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

// Only the owner sets a job's grant: a platform admin who manages the job
// is refused, someone else does not find it, and a coding agent's token is
// told to propose it instead.
func TestOnlyTheOwnerSetsAJobsGrant(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	admin := f.Session("root-cccccccc", "javo-admins")
	bob := f.Session("bob-0000")
	wantTitle(t, "admin", f.Do("PUT", "/api/jobs/plainjob/connectors?owner="+apitest.LocalAlice(), searchGrant, admin),
		http.StatusForbidden, reasons.Msg(reasons.MsgJobGrantOwnerOnly))
	wantCode(t, "bob", f.Do("PUT", "/api/jobs/plainjob/connectors?owner="+apitest.LocalAlice(), searchGrant, bob), http.StatusNotFound)
	wantTitle(t, "agent", f.agent("PUT", "/api/jobs/plainjob/connectors", searchGrant), http.StatusForbidden, reasons.Msg(reasons.MsgJobGrantAgentProposes))
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

// proposeGrant has the coding agent propose grant for job and returns the plan.
func (f grantFixture) proposeGrant(t *testing.T, job, grant string) plans.Plan {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"source": "mcp:pi", "proposal": map[string]any{
		"action": "grant-job-connectors", "target": job, "params": map[string]string{"connectors": grant, "version": "999"},
	}})
	w := f.agent("POST", "/api/plans", string(body))
	wantCode(t, "propose", w, http.StatusCreated)
	return apitest.Decode[plans.Plan](t, w)
}

// A coding agent proposes the grant; the plan pins the job's version and
// shows what the job runs and the tools; the owner approves it and the job
// holds the grant, after which the agent can no longer change the job.
func TestAnAgentProposesAGrantTheOwnerApproves(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	wantCode(t, "schedule", f.Do("PUT", "/api/jobs/plainjob", `{"displayName":"plainjob","template":"lab","engine":"papermill","source":"reports/sales.ipynb","schedule":{"cron":"0 3 * * *","timeZone":"UTC"}}`, f.alice), http.StatusOK)
	job := f.stored(t, "plainjob")
	p := f.proposeGrant(t, "plainjob", `[{"connector":"fake","tools":["search"]}]`)
	if p.Planned.Params["version"] == "999" || p.Planned.Params["version"] != jsonInt(job.Version) || p.Planned.TargetName != "plainjob" {
		t.Fatalf("planned %+v", p.Planned)
	}
	for _, s := range []string{"reports/sales.ipynb", "lab", "0 3 * * *", "fake: search"} {
		if !strings.Contains(p.Planned.Summary, s) {
			t.Fatalf("summary %q lacks %q", p.Planned.Summary, s)
		}
	}
	if i := slices.IndexFunc(p.Planned.Changes, func(c actions.Change) bool { return c.Field == "fake" }); i < 0 || p.Planned.Changes[i].From != "" || p.Planned.Changes[i].To != "search" {
		t.Fatalf("changes %+v", p.Planned.Changes)
	}
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 0 {
		t.Fatalf("proposing changed the job: %+v", got)
	}

	if got := f.decide(t, p.ID, http.StatusOK); got.State != plans.Applied {
		t.Fatalf("approved %+v", got)
	}
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 1 || !slices.Equal(got[0].Tools, []string{"search"}) {
		t.Fatalf("stored %+v", got)
	}

	// The job now holds a credential: the agent cannot change or rewrite it,
	// nor make a job with a grant, but may still propose.
	wantTitle(t, "agent update", f.agent("PUT", "/api/jobs/plainjob", `{"displayName":"plainjob","template":"lab","engine":"command","command":"python other.py"}`),
		http.StatusForbidden, reasons.Msg(reasons.MsgAgentNeedsPerson))
	wantTitle(t, "agent create", f.agent("POST", "/api/jobs", `{"displayName":"x","template":"lab","engine":"command","command":"true","connectors":[{"connector":"fake","tools":["search"]}]}`),
		http.StatusForbidden, reasons.Msg(reasons.MsgJobGrantAgentProposes))
	f.proposeGrant(t, "plainjob", `[]`)
}

func jsonInt(v int64) string { b, _ := json.Marshal(v); return string(b) }

func (f grantFixture) decide(t *testing.T, id string, want int) plans.Plan {
	t.Helper()
	w := f.Do("POST", "/api/plans/"+id+"/approve", "", f.alice)
	wantCode(t, "approve", w, want)
	return apitest.Decode[plans.Plan](t, w)
}

// A plan approved after the job changed is refused: the owner approved
// what the job ran when it was asked.
func TestAGrantPlanIsRefusedOnceTheJobChanged(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	p := f.proposeGrant(t, "plainjob", `[{"connector":"fake","tools":["search"]}]`)
	wantCode(t, "rewrite", f.Do("PUT", "/api/jobs/plainjob", `{"displayName":"plainjob","template":"lab","engine":"command","command":"python other.py"}`, f.alice), http.StatusOK)
	wantTitle(t, "approve", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusConflict, reasons.Msg(reasons.MsgJobChangedSinceAsked))
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

// Changing a job keeps its grant, whatever the form sends.
func TestUpdatingAJobKeepsItsGrant(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	wantCode(t, "grant", f.Do("PUT", "/api/jobs/plainjob/connectors", searchGrant, f.alice), http.StatusOK)
	wantCode(t, "update", f.Do("PUT", "/api/jobs/plainjob", `{"displayName":"plainjob","template":"lab","engine":"command","command":"python other.py","connectors":[]}`, f.alice), http.StatusOK)
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 1 || !slices.Equal(got[0].Tools, []string{"list", "search"}) {
		t.Fatalf("stored %+v", got)
	}
}

// A job made with a grant holds it from the start.
func TestAJobIsMadeWithAGrant(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	w := f.Do("POST", "/api/jobs", `{"displayName":"Reviews","template":"lab","engine":"command","command":"python reviews.py","connectors":[{"connector":"fake","tools":["search"]}]}`, f.alice)
	wantCode(t, "create", w, http.StatusCreated)
	if got := f.grantOf(t, "reviews"); len(got) != 1 || got[0].Connector != "fake" {
		t.Fatalf("grant %+v", got)
	}
	w = f.Do("POST", "/api/jobs", `{"displayName":"Posts","template":"lab","engine":"command","command":"python posts.py","connectors":[{"connector":"fake","tools":["post"]}]}`, f.alice)
	wantCode(t, "create with a write", w, http.StatusUnprocessableEntity)
}

// The job page tells whether the owner's connection to each granted
// connector works.
func TestTheJobPageShowsTheOwnersConnection(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	wantCode(t, "grant", f.Do("PUT", "/api/jobs/plainjob/connectors", searchGrant, f.alice), http.StatusOK)
	ctx := context.Background()
	if err := f.Vault.Put(ctx, model.Actor{Person: apitest.LocalAlice()}, f.fake, apitest.LocalAlice(), vault.Tokens{Access: "tok-placeholder"}); err != nil {
		t.Fatal(err)
	}
	if got := f.grantOf(t, "plainjob"); len(got) != 1 || got[0].Status != "active" {
		t.Fatalf("connected: %+v", got)
	}
	row, err := f.Db.ConnectorConnections().Get(ctx, f.fake.ID, apitest.LocalAlice())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Db.ConnectorConnections().SetStatus(ctx, row.ID, store.ConnectionNeedsReauth); err != nil {
		t.Fatal(err)
	}
	if got := f.grantOf(t, "plainjob"); len(got) != 1 || got[0].Status != "needs_reauth" {
		t.Fatalf("lapsed: %+v", got)
	}
}

// With connectors off a job can be granted nothing, and an empty grant is
// no change at all.
func TestNoGrantWhileConnectorsAreOff(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t, true)
	wantTitle(t, "grant", f.Do("PUT", "/api/jobs/plainjob/connectors", searchGrant, f.alice), http.StatusConflict, reasons.Msg(reasons.MsgConnectorsOff))
	wantCode(t, "empty grant", f.Do("PUT", "/api/jobs/plainjob/connectors", `{"connectors":[]}`, f.alice), http.StatusOK)
}

// A job deleted and made again under the same name is not the job a grant
// was asked for, though its version starts over: approving the old plan is
// refused.
func TestAGrantPlanIsRefusedForAJobMadeAgain(t *testing.T) {
	t.Parallel()
	f := newGrantFixture(t)
	p := f.proposeGrant(t, "plainjob", `[{"connector":"fake","tools":["search"]}]`)
	old := f.stored(t, "plainjob")
	wantCode(t, "delete", f.agent("DELETE", "/api/jobs/plainjob", ""), http.StatusNoContent)
	if err := f.Db.Jobs().Purge(context.Background(), model.Actor{System: model.SystemController}, old.ID); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "make again", f.agent("POST", "/api/jobs", `{"displayName":"plainjob","template":"lab","engine":"command","command":"python other.py"}`), http.StatusCreated)
	if again := f.stored(t, "plainjob"); again.Version != old.Version {
		t.Fatalf("versions %d and %d: the test needs them equal", old.Version, again.Version)
	}
	wantTitle(t, "approve", f.Do("POST", "/api/plans/"+p.ID+"/approve", "", f.alice), http.StatusConflict, reasons.Msg(reasons.MsgJobChangedSinceAsked))
	if got := f.stored(t, "plainjob").Spec.Connectors; len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}
