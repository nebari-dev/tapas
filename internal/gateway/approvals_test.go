package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/workload"
)

// approvalJSON is a request as the API answers it.
type approvalJSON struct {
	ID    string
	State string
	Step  int
	Title string
	App   struct{ Name, DisplayName, Owner, OwnerName string }
	Steps []struct {
		Approvers []struct{ Person, Group, DisplayName string }
		Decision  *struct{ Decision, By, ByName, Comment string }
	}
}

// approvalsFixture is a gateway with app approvals on, the purchases app of
// dave with read-write API access, a coding agent of dave's, and alice, bob
// and carol signed in once.
type approvalsFixture struct {
	*apitest.Fixture
	purchases, agent *model.App
}

func newApprovalsFixture(t *testing.T, on bool, change ...func(*apitest.Options, *model.Template)) *approvalsFixture {
	t.Helper()
	dave := apitest.PersonID("dave")
	purchases := gatewaytest.Workspace("purchases", dave, "Purchases")
	purchases.APIAccess = model.APIAccessReadWrite
	agent := gatewaytest.App(dave, "helper")
	agent.Template, agent.APIAccess = "coder", model.APIAccessReadWrite
	o := apitest.Options{
		Approvals: on,
		People:    []apitest.TestPerson{{Username: "alice"}, {Username: "bob"}, {Username: "carol"}, {Username: "dave"}},
	}
	tpl := gatewaytest.Template("streamlit", "streamlit")
	for _, c := range change {
		c(&o, tpl)
	}
	f := apitest.New(t, o, tpl, apitest.CodingAgentTemplate(), purchases, agent)
	return &approvalsFixture{Fixture: f, purchases: f.GetWorkspace(dave, "purchases"), agent: f.GetWorkspace(dave, "helper")}
}

// appAt has the fixture's apps served at addr.
func appAt(addr string) func(*apitest.Options, *model.Template) {
	return func(o *apitest.Options, _ *model.Template) {
		o.AppAddr = func(context.Context, workload.Ref, int32) (string, error) { return addr, nil }
	}
}

// laptopRequest is the issue's sample: Alice asks for a laptop, Bob (her
// manager) approves, then anyone in finance.
func laptopRequest() string {
	b, _ := json.Marshal(map[string]any{
		"title": "Laptop for Alice, £1,200", "details": "Summary: a 14 inch laptop, within the team's budget.",
		"requestedBy": apitest.PersonID("alice"),
		"steps": []any{
			map[string]any{"approvers": []any{map[string]string{"person": apitest.PersonID("bob")}}},
			map[string]any{"approvers": []any{map[string]string{"group": "finance"}}},
		},
	})
	return string(b)
}

func (f *approvalsFixture) create(t *testing.T, appToken string) approvalJSON {
	t.Helper()
	w := f.Bearer("POST", "/api/approval-requests", laptopRequest(), appToken, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[approvalJSON](t, w)
}

func TestPurchaseRequestIsApprovedByBobThenFinance(t *testing.T) {
	t.Parallel()
	f := newApprovalsFixture(t, true)
	app := f.AppToken(f.purchases, token.ScopeReadWrite)
	r := f.create(t, app)
	if r.State != "pending" || r.App.Name != "purchases" || r.App.DisplayName != "Purchases" || r.App.OwnerName != "Dave" || r.Steps[0].Approvers[0].DisplayName != "Bob" {
		t.Fatalf("created %+v", r)
	}
	bob := f.Session(apitest.PersonID("bob"))
	carol := f.Session(apitest.PersonID("carol"), "finance")
	inbox := func(c *http.Cookie) []approvalJSON {
		t.Helper()
		w := f.Do("GET", "/api/approval-requests", "", c)
		if w.Code != http.StatusOK {
			t.Fatalf("inbox: %d %s", w.Code, w.Body)
		}
		return apitest.Decode[[]approvalJSON](t, w)
	}
	if got := inbox(bob); len(got) != 1 || got[0].ID != r.ID {
		t.Fatalf("bob's inbox %+v", got)
	}
	if got := inbox(carol); len(got) != 0 {
		t.Fatalf("carol is asked before bob decided: %+v", got)
	}

	// Neither the app nor bob's own API token can decide for him.
	decide := `{"decision":"approve","comment":"Within budget"}`
	if w := f.Bearer("POST", "/api/approval-requests/"+r.ID+"/decide", decide, app, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the app deciding: %d %s", w.Code, w.Body)
	}
	bobToken := f.NewToken(bob, `{"name":"laptop","scope":"read-write"}`).Token
	if w := f.Bearer("POST", "/api/approval-requests/"+r.ID+"/decide", decide, bobToken, nil); w.Code != http.StatusForbidden {
		t.Fatalf("bob's token deciding: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/approval-requests/"+r.ID+"/decide", decide, carol); w.Code != http.StatusForbidden ||
		apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgApprovalNotYourTurn) {
		t.Fatalf("carol before bob: %d %s", w.Code, w.Body)
	}

	if w := f.Do("POST", "/api/approval-requests/"+r.ID+"/decide", decide, bob); w.Code != http.StatusOK {
		t.Fatalf("bob approves: %d %s", w.Code, w.Body)
	}
	if got := inbox(carol); len(got) != 1 {
		t.Fatalf("carol's inbox after bob: %+v", got)
	}
	if w := f.Do("POST", "/api/approval-requests/"+r.ID+"/decide", `{"decision":"approve"}`, carol); w.Code != http.StatusOK {
		t.Fatalf("carol approves: %d %s", w.Code, w.Body)
	}

	// The app polls and continues.
	w := f.Bearer("GET", "/api/approval-requests/"+r.ID, "", app, nil)
	got := apitest.Decode[approvalJSON](t, w)
	if w.Code != http.StatusOK || got.State != "approved" || got.Steps[0].Decision.By != apitest.PersonID("bob") ||
		got.Steps[0].Decision.Comment != "Within budget" || got.Steps[1].Decision.By != apitest.PersonID("carol") {
		t.Fatalf("the app reads %d %+v", w.Code, got)
	}
	if w := f.Do("POST", "/api/approval-requests/"+r.ID+"/decide", decide, carol); w.Code != http.StatusConflict {
		t.Fatalf("deciding again: %d %s", w.Code, w.Body)
	}

	evs, _ := f.Db.Audit().List(context.Background(), 20)
	want := map[string]string{"approval.create": apitest.PersonID("dave"), "approval.approve": ""}
	seen := map[string]int{}
	for _, e := range evs {
		if _, ok := want[e.Action]; !ok {
			continue
		}
		seen[e.Action]++
		if e.ObjectName != r.ID || e.ObjectKind != "approval" {
			t.Errorf("audit %+v", e)
		}
		if e.Action == "approval.approve" && e.Via != "session" {
			t.Errorf("a decision not made in a session: %+v", e)
		}
	}
	if seen["approval.create"] != 1 || seen["approval.approve"] != 2 {
		t.Fatalf("audit rows %v", seen)
	}
}

func TestOnlyAnAppsOwnTokenAsksForApproval(t *testing.T) {
	t.Parallel()
	f := newApprovalsFixture(t, true)
	dave := f.Session(apitest.PersonID("dave"))
	personal := f.NewToken(dave, `{"name":"laptop","scope":"read-write"}`).Token
	for name, w := range map[string]int{
		"a session":           f.Do("POST", "/api/approval-requests", laptopRequest(), dave).Code,
		"a personal token":    f.Bearer("POST", "/api/approval-requests", laptopRequest(), personal, nil).Code,
		"an app's read token": f.Bearer("POST", "/api/approval-requests", laptopRequest(), f.AppToken(f.purchases, token.ScopeRead), nil).Code,
		"a coding agent":      f.Bearer("POST", "/api/approval-requests", laptopRequest(), f.AppToken(f.agent, token.ScopeReadWrite), nil).Code,
	} {
		if w != http.StatusForbidden && w != http.StatusUnauthorized {
			t.Errorf("%s asks: %d", name, w)
		}
	}
}

func TestOnlyTheAskingAppAndNamedPeopleReadARequest(t *testing.T) {
	t.Parallel()
	f := newApprovalsFixture(t, true)
	app := f.AppToken(f.purchases, token.ScopeReadWrite)
	r := f.create(t, app)
	path := "/api/approval-requests/" + r.ID
	for name, c := range map[string]*http.Cookie{
		"dave, the app's owner": f.Session(apitest.PersonID("dave")),
		"alice, who asked":      f.Session(apitest.PersonID("alice")),
	} {
		if w := f.Do("GET", path, "", c); w.Code != http.StatusNotFound {
			t.Errorf("%s reads: %d", name, w.Code)
		}
	}
	if w := f.Do("GET", path, "", f.Session(apitest.PersonID("carol"), "finance")); w.Code != http.StatusOK {
		t.Fatalf("carol, named by group, reads: %d", w.Code)
	}
	if w := f.Bearer("GET", "/api/approval-requests", "", app, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the app lists people's inboxes: %d", w.Code)
	}
	if w := f.Bearer("POST", path+"/cancel", "", app, nil); w.Code != http.StatusOK || apitest.Decode[approvalJSON](t, w).State != "cancelled" {
		t.Fatalf("the app withdraws: %d %s", w.Code, w.Body)
	}
}

func TestABadRequestNamesItsField(t *testing.T) {
	t.Parallel()
	f := newApprovalsFixture(t, true)
	w := f.Bearer("POST", "/api/approval-requests",
		`{"title":"Laptop","steps":[{"approvers":[{"person":"mallory"}]}]}`, f.AppToken(f.purchases, token.ScopeReadWrite), nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown person: %d %s", w.Code, w.Body)
	}
	p := apitest.Decode[apitest.Problem](t, w)
	if len(p.Errors) != 1 || p.Errors[0].Location != "body.steps" || p.Errors[0].Message != reasons.Msg(reasons.MsgApprovalUnknownPerson, "mallory") {
		t.Fatalf("problem %+v", p)
	}
}

func TestAppApprovalsAreOffByDefault(t *testing.T) {
	t.Parallel()
	f := newApprovalsFixture(t, false)
	if w := f.Bearer("POST", "/api/approval-requests", laptopRequest(), f.AppToken(f.purchases, token.ScopeReadWrite), nil); w.Code != http.StatusNotFound {
		t.Fatalf("create while off: %d %s", w.Code, w.Body)
	}
	if w := f.Do("GET", "/api/approval-requests", "", f.Session(apitest.PersonID("bob"))); w.Code != http.StatusNotFound {
		t.Fatalf("inbox while off: %d", w.Code)
	}
}

// The purchases app, served by a test server, names a callback path: after
// each decision the gateway posts to the app itself, with no credential, and
// the app reads the outcome with its own token, as the callback is only a
// nudge.
func TestThePurchaseAppIsCalledBackAndReadsTheOutcome(t *testing.T) {
	t.Parallel()
	type call struct {
		path, auth, cookie, contentType string
		body                            map[string]any
	}
	calls := make(chan call, 10)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		calls <- call{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("Content-Type"), b}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(app.Close)
	f := newApprovalsFixture(t, true, appAt(strings.TrimPrefix(app.URL, "http://")))
	tok := f.AppToken(f.purchases, token.ScopeReadWrite)
	var body map[string]any
	_ = json.Unmarshal([]byte(laptopRequest()), &body)
	body["callbackPath"] = "/approvals/callback"
	raw, _ := json.Marshal(body)
	w := f.Bearer("POST", "/api/approval-requests", string(raw), tok, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	id := apitest.Decode[approvalJSON](t, w).ID
	ctx := context.Background()

	if w := f.Do("POST", "/api/approval-requests/"+id+"/decide", `{"decision":"approve"}`, f.Session(apitest.PersonID("bob"))); w.Code != http.StatusOK {
		t.Fatalf("bob approves: %d %s", w.Code, w.Body)
	}
	if n, err := f.ApprovalCallbacks.SendDue(ctx); n != 1 || err != nil {
		t.Fatalf("callbacks sent %d %v", n, err)
	}
	got := <-calls
	if !strings.HasSuffix(got.path, "/approvals/callback") || got.auth != "" || got.cookie != "" || got.contentType != "application/json" ||
		got.body["id"] != id || got.body["state"] != "pending" || got.body["step"] != float64(1) {
		t.Fatalf("callback %+v", got)
	}
	if w := f.Do("POST", "/api/approval-requests/"+id+"/decide", `{"decision":"decline","comment":"Over budget"}`, f.Session(apitest.PersonID("carol"), "finance")); w.Code != http.StatusOK {
		t.Fatalf("carol turns it down: %d %s", w.Code, w.Body)
	}
	if n, _ := f.ApprovalCallbacks.SendDue(ctx); n != 1 {
		t.Fatal("no callback for the outcome")
	}
	if got := <-calls; got.body["state"] != "declined" {
		t.Fatalf("outcome callback %+v", got)
	}
	r := apitest.Decode[approvalJSON](t, f.Bearer("GET", "/api/approval-requests/"+id, "", tok, nil))
	if r.State != "declined" || r.Steps[1].Decision.Comment != "Over budget" {
		t.Fatalf("the app reads %+v", r)
	}
}

// Carol and erin are both in finance, the middle of three steps, and decide
// it at the same moment. One decides it; the other is told, with 409, that
// the step was decided and where the request stands now. Frank, named only
// on the last step, and bob, who decided the first, were never approvers of
// finance's step and get 403.
func TestTwoApproversRaceOnAMiddleStep(t *testing.T) {
	t.Parallel()
	f := newApprovalsFixture(t, true, func(o *apitest.Options, _ *model.Template) {
		o.People = append(o.People, apitest.TestPerson{Username: "erin"}, apitest.TestPerson{Username: "frank"})
	})
	app := f.AppToken(f.purchases, token.ScopeReadWrite)
	body, _ := json.Marshal(map[string]any{
		"title": "Laptop for Alice, £1,200", "requestedBy": apitest.PersonID("alice"),
		"steps": []any{
			map[string]any{"approvers": []any{map[string]string{"person": apitest.PersonID("bob")}}},
			map[string]any{"approvers": []any{map[string]string{"group": "finance"}}},
			map[string]any{"approvers": []any{map[string]string{"person": apitest.PersonID("frank")}}},
		},
	})
	w := f.Bearer("POST", "/api/approval-requests", string(body), app, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	r := apitest.Decode[approvalJSON](t, w)
	decide := "/api/approval-requests/" + r.ID + "/decide"
	if w := f.Do("POST", decide, `{"decision":"approve"}`, f.Session(apitest.PersonID("bob"))); w.Code != http.StatusOK {
		t.Fatalf("bob approves: %d %s", w.Code, w.Body)
	}

	if w := f.Do("POST", decide, `{"decision":"approve"}`, f.Session(apitest.PersonID("frank"))); w.Code != http.StatusForbidden ||
		apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgApprovalNotYourTurn) {
		t.Fatalf("frank on finance's step: %d %s", w.Code, w.Body)
	}

	finance := []*http.Cookie{f.Session(apitest.PersonID("carol"), "finance"), f.Session(apitest.PersonID("erin"), "finance")}
	answers := make([]*httptest.ResponseRecorder, len(finance))
	var wg sync.WaitGroup
	for i, c := range finance {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = f.Do("POST", decide, `{"decision":"approve"}`, c)
		}()
	}
	wg.Wait()
	won, lost := answers[0], answers[1]
	if won.Code != http.StatusOK {
		won, lost = lost, won
	}
	if won.Code != http.StatusOK || lost.Code != http.StatusConflict {
		t.Fatalf("answers %d %s and %d %s, want one 200 and one 409", answers[0].Code, answers[0].Body, answers[1].Code, answers[1].Body)
	}
	if got, want := apitest.Decode[apitest.Problem](t, lost).Title, reasons.Msg(reasons.MsgApprovalStepDecided, 3, 3); got != want {
		t.Fatalf("the losing approver reads %q, want %q", got, want)
	}

	// Bob decided the first step, not finance's: still 403.
	if w := f.Do("POST", decide, `{"decision":"approve"}`, f.Session(apitest.PersonID("bob"))); w.Code != http.StatusForbidden {
		t.Fatalf("bob after the race: %d %s", w.Code, w.Body)
	}
}
